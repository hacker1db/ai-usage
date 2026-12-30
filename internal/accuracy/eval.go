package accuracy

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"ai-usage/internal/pricing"
	"ai-usage/internal/sources"
	"ai-usage/internal/usage"
)

type Row struct {
	Source    string   `json:"source"`
	Profile   string   `json:"profile"`
	Model     string   `json:"model"`
	Start     string   `json:"window_start"`
	End       string   `json:"window_end"`
	Metric    string   `json:"metric"`
	Truth     float64  `json:"truth"`
	Collected float64  `json:"collected"`
	Absolute  float64  `json:"abs_error"`
	Relative  *float64 `json:"rel_error"`
}

type comparison struct {
	want, got                          usage.Metrics
	usd, estimate, weighted, costError float64
	flags                              map[string]bool
	unknown                            bool
	priced                             bool
	unpriced                           int64
}

func (c *comparison) flag(name string) {
	if c.flags == nil {
		c.flags = map[string]bool{}
	}
	c.flags[name] = true
}

func (c *comparison) add(x comparison) {
	c.want.Add(x.want)
	c.got.Add(x.got)
	c.usd += x.usd
	c.estimate += x.estimate
	c.weighted += x.weighted
	c.costError += x.costError
	c.priced = c.priced || x.priced
	c.unpriced += x.unpriced
	for f := range x.flags {
		c.flag(f)
	}
}

func classes(m usage.Metrics) []int64 {
	return []int64{m.Input - m.Cached - m.CacheWrite, m.Cached, m.CacheWrite - m.CacheWrite1h, m.CacheWrite1h, m.Output - m.Reasoning, m.Reasoning}
}

func (c *comparison) score(k usage.Key) {
	a, b := classes(c.want), classes(c.got)
	for i := range a {
		c.weighted += math.Abs(float64(a[i] - b[i]))
	}
	if k.Tool == usage.ToolM365 {
		return
	}
	if c.want.Requests == 0 {
		_, _, known := reference(event{source: k.Tool, model: k.Model, Metrics: c.got})
		c.unknown = !known
	}
	if c.unknown {
		c.unpriced = c.want.Total
		c.usd = 0
		c.estimate = 0
		return
	}
	c.priced = true
	c.costError = math.Abs(c.usd - c.estimate)
	if c.costError < 1e-10 {
		c.costError = 0
	}
}

func metric(k usage.Key, start, end, name string, want, got, abs float64) Row {
	if abs < 1e-10 {
		abs = 0
	}
	r := Row{k.Tool, k.Profile, k.Model, start, end, name, want, got, abs, nil}
	if want != 0 {
		v := abs / want
		r.Relative = &v
	}
	return r
}

func (c comparison) rows(k usage.Key, start, end string) []Row {
	var rows []Row
	add := func(name string, want, got int64) {
		rows = append(rows, metric(k, start, end, name, float64(want), float64(got), math.Abs(float64(want-got))))
	}
	a, b := c.want, c.got
	add("requests", a.Requests, b.Requests)
	if k.Tool == usage.ToolM365 {
		return rows
	}
	add("input", a.Input, b.Input)
	add("cached", a.Cached, b.Cached)
	add("cache_write", a.CacheWrite, b.CacheWrite)
	add("cache_write_1h", a.CacheWrite1h, b.CacheWrite1h)
	add("output", a.Output, b.Output)
	add("reasoning", a.Reasoning, b.Reasoning)
	add("total", a.Total, b.Total)
	rows = append(rows, metric(k, start, end, "token_weighted", float64(a.Total), float64(b.Total), c.weighted))
	if c.priced {
		rows = append(rows, metric(k, start, end, "cost", c.usd, c.estimate, math.Abs(c.usd-c.estimate)), metric(k, start, end, "cost_weighted", c.usd, c.estimate, c.costError))
	}
	if c.unpriced > 0 {
		add("unpriced_tokens", c.unpriced, 0)
	}
	return rows
}

func Run(o sources.Options, start, end time.Time, daily bool) ([]Row, []string, error) {
	if o.Claude == nil {
		o.Claude = sources.DefaultClaudeDirs()
	}
	l, err := truth(o)
	if err != nil {
		return nil, nil, err
	}
	agg := usage.NewAggregator(start, usage.Daily)
	statuses, _ := sources.CollectAll(agg, o, nil)
	if !l.unchanged() {
		return nil, nil, fmt.Errorf("usage files changed during collection, rerun the comparison")
	}
	var notes []string
	for _, s := range statuses {
		if s.Status == "not found" {
			continue
		}
		stale := strings.HasPrefix(s.Status, "stale:")
		if stale {
			notes = append(notes, s.Source+" stale")
		}
		if s.Status != "ok" && !stale || len(s.Errors) > 0 {
			return nil, nil, fmt.Errorf("%s: collector reported incomplete data", s.Source)
		}
	}
	days := map[usage.Key]comparison{}
	for _, id := range slices.Sorted(maps.Keys(l.events)) {
		e := l.events[id]
		if e.at.IsZero() {
			return nil, nil, fmt.Errorf("%s: missing usage timestamp", e.source)
		}
		if e.at.Before(start) || !e.at.Before(end) {
			continue
		}
		k := usage.Key{Bucket: e.at.Local().Format(time.DateOnly), Tool: e.source, Profile: e.profile, Model: e.model}
		c := days[k]
		c.want.Add(e.Metrics)
		if e.source != usage.ToolM365 {
			usd, flags, ok := reference(e)
			c.usd += usd
			c.unknown = c.unknown || !ok
			for _, f := range flags {
				c.flag(f)
			}
		}
		days[k] = c
	}
	for _, r := range agg.Rows() {
		if r.Bucket >= end.Format(time.DateOnly) {
			continue
		}
		k := r.Key
		k.Model = strings.TrimSuffix(k.Model, pricing.LongSuffix)
		c := days[k]
		c.got.Add(r.Metrics)
		c.estimate += estimate(r)
		days[k] = c
	}
	sums := map[usage.Key]comparison{}
	rows := []Row{}
	for _, k := range sortedKeys(days) {
		c := days[k]
		c.score(k)
		if daily {
			day, _ := time.Parse(time.DateOnly, k.Bucket)
			rows = append(rows, c.rows(k, k.Bucket, day.AddDate(0, 0, 1).Format(time.DateOnly))...)
		}
		k.Bucket = ""
		for _, scope := range []usage.Key{k, {Tool: k.Tool, Profile: "*", Model: "*"}, {Tool: "*", Profile: "*", Model: "*"}} {
			sum := sums[scope]
			sum.add(c)
			sums[scope] = sum
		}
	}
	for _, src := range []string{usage.ToolClaude, usage.ToolCodex, usage.ToolCopilot, usage.ToolAntigravity, usage.ToolPi, usage.ToolProxy, usage.ToolGateway, usage.ToolM365} {
		if _, ok := sums[usage.Key{Tool: src, Profile: "*", Model: "*"}]; !ok {
			notes = append(notes, src+" no observations")
		}
	}
	for _, k := range sortedKeys(sums) {
		c := sums[k]
		if k.Profile != "*" {
			switch k.Profile {
			case "personal", "work-subscription", "personal-chatgpt", "github-copilot", "work-m365":
				c.flag("subscription_or_credits")
			case "work-foundry":
				c.flag("metered")
			}
			if len(c.flags) > 0 {
				notes = append(notes, fmt.Sprintf("%s/%s/%s %s", k.Tool, k.Profile, k.Model, strings.Join(slices.Sorted(maps.Keys(c.flags)), ",")))
			}
		}
		if !daily || k.Profile == "*" {
			rows = append(rows, c.rows(k, start.Format(time.DateOnly), end.Format(time.DateOnly))...)
		}
	}
	return rows, notes, nil
}

func sortedKeys(m map[usage.Key]comparison) []usage.Key {
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, b usage.Key) int {
		if a == b {
			return 0
		}
		if a.Less(b) {
			return -1
		}
		return 1
	})
	return keys
}
