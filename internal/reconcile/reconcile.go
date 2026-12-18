package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/m365"
	"ai-usage/internal/pricing"
	"ai-usage/internal/sources"
	"ai-usage/internal/usage"
)

type Login string

const (
	LoginOK          Login = "ok"
	LoginMissing     Login = "missing"
	LoginExpired     Login = "expired"
	LoginDenied      Login = "denied"
	LoginUnreachable Login = "unreachable"
	LoginError       Login = "error"
)

const (
	StatusMatch       = "match"
	StatusDrift       = "drift"
	StatusNoData      = "no-data"
	StatusBlocked     = "blocked"
	StatusUnreachable = "unreachable"
)

const (
	MetricInput   = "input_tokens"
	MetricOutput  = "output_tokens"
	MetricCost    = "cost_usd"
	MetricCredits = "ai_credits"
	MetricActions = "actions"
)

const RelTolerance = 0.02

type Window struct {
	Start time.Time
	End   time.Time
}

func LastDays(now time.Time, days int) Window {
	end := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return Window{Start: end.AddDate(0, 0, -days), End: end}
}

func (w Window) Contains(t time.Time) bool { return !t.Before(w.Start) && t.Before(w.End) }

func (w Window) Months() []string {
	var out []string
	for m := time.Date(w.Start.Year(), w.Start.Month(), 1, 0, 0, 0, 0, time.UTC); m.Before(w.End); m = m.AddDate(0, 1, 0) {
		out = append(out, m.Format("2006-01"))
	}
	return out
}

func (w Window) Days() []string {
	var out []string
	for d := w.Start; d.Before(w.End); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format("2006-01-02"))
	}
	return out
}

type Metric struct {
	Name      string  `json:"metric"`
	Model     string  `json:"model,omitempty"`
	Truth     float64 `json:"truth"`
	Collected float64 `json:"collected"`
}

func (m Metric) AbsError() float64 { return math.Abs(m.Collected - m.Truth) }

func (m Metric) RelError() float64 {
	if m.Truth == 0 {
		if m.Collected == 0 {
			return 0
		}
		return 1
	}
	return m.AbsError() / math.Abs(m.Truth)
}

func (m Metric) Drifted() bool {
	floor := 1.0
	if m.Name == MetricCost {
		floor = 0.01
	}
	return m.AbsError() >= floor && m.RelError() > RelTolerance
}

type Gap struct {
	Date   string `json:"date"`
	Model  string `json:"model"`
	Input  int64  `json:"input_tokens"`
	Output int64  `json:"output_tokens"`
}

type Result struct {
	Source      string   `json:"source"`
	Profile     string   `json:"profile,omitempty"`
	Authority   string   `json:"authority"`
	Login       Login    `json:"login"`
	Message     string   `json:"message,omitempty"`
	Fix         string   `json:"fix,omitempty"`
	Metrics     []Metric `json:"metrics,omitempty"`
	LocalTokens int64    `json:"local_tokens,omitempty"`
	Gaps        []Gap    `json:"gaps,omitempty"`
}

func (r Result) Status() string {
	switch {
	case r.Login == LoginUnreachable:
		return StatusUnreachable
	case r.Login != LoginOK:
		return StatusBlocked
	case len(r.Metrics) == 0:
		return StatusNoData
	}
	for _, m := range r.Metrics {
		if m.Drifted() {
			return StatusDrift
		}
	}
	return StatusMatch
}

type Row struct {
	Source      string  `json:"source"`
	Profile     string  `json:"profile"`
	Model       string  `json:"model"`
	WindowStart string  `json:"window_start"`
	WindowEnd   string  `json:"window_end"`
	Metric      string  `json:"metric"`
	Truth       float64 `json:"truth"`
	Collected   float64 `json:"collected"`
	AbsError    float64 `json:"abs_error"`
	RelError    float64 `json:"rel_error"`
}

type Snapshot struct {
	Generated   time.Time `json:"generated"`
	WindowStart string    `json:"window_start"`
	WindowEnd   string    `json:"window_end"`
	Results     []Result  `json:"results"`
}

func (s Snapshot) Rows() []Row {
	var out []Row
	for _, r := range s.Results {
		for _, m := range r.Metrics {
			model := m.Model
			if model == "" {
				model = "*"
			}
			out = append(out, Row{Source: r.Source, Profile: r.Profile, Model: model, WindowStart: s.WindowStart,
				WindowEnd: s.WindowEnd, Metric: m.Name, Truth: m.Truth, Collected: m.Collected,
				AbsError: m.AbsError(), RelError: m.RelError()})
		}
	}
	return out
}

type Provider interface {
	Name() string
	Fetch(ctx context.Context, w Window, l Local) []Result
}

func Run(ctx context.Context, now time.Time, w Window, l Local, providers []Provider) Snapshot {
	s := Snapshot{Generated: now.UTC(), WindowStart: w.Start.Format("2006-01-02"),
		WindowEnd: w.End.AddDate(0, 0, -1).Format("2006-01-02")}
	for _, p := range providers {
		s.Results = append(s.Results, p.Fetch(ctx, w, l)...)
	}
	return s
}

type Local struct {
	rows []usage.Row
}

func NewLocal(rows []usage.Row) Local { return Local{rows: rows} }

func CollectLocal(o sources.Options, w Window) (Local, []sources.Status) {
	agg := usage.NewAggregator(w.Start, usage.Hourly)
	st, _ := sources.CollectAll(agg, o, nil)
	return Local{rows: agg.Rows()}, st
}

type LocalSum struct {
	Metrics usage.Metrics
	Credits float64
	Cost    pricing.Estimate
	ByModel map[string]usage.Metrics
	ByDay   map[string]map[string]usage.Metrics
}

func bucketTime(b string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, b, time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (l Local) Sum(w Window, match func(k usage.Key) bool) LocalSum {
	out := LocalSum{ByModel: map[string]usage.Metrics{}, ByDay: map[string]map[string]usage.Metrics{}}
	for _, r := range l.rows {
		t, ok := bucketTime(r.Bucket)
		if !ok || !w.Contains(t) || !match(r.Key) {
			continue
		}
		out.Metrics.Add(r.Metrics)
		out.Credits += r.CopilotAIU
		if r.Tool == usage.ToolCopilot && r.CopilotAIU > 0 {
			out.Cost.AddCredits(r.CopilotAIU, r.Metrics)
		} else {
			out.Cost.Add(r.Model, r.Metrics)
		}
		m := out.ByModel[r.Model]
		m.Add(r.Metrics)
		out.ByModel[r.Model] = m
		day := t.UTC().Format("2006-01-02")
		if out.ByDay[day] == nil {
			out.ByDay[day] = map[string]usage.Metrics{}
		}
		d := out.ByDay[day][r.Model]
		d.Add(r.Metrics)
		out.ByDay[day][r.Model] = d
	}
	return out
}

func Classify(err error) (Login, string, string) {
	if err == nil {
		return LoginOK, "", ""
	}
	msg, fix := err.Error(), billing.FixOf(err)
	var ge *m365.GraphError
	var ee *exec.Error
	lower := strings.ToLower(msg)
	switch {
	case errors.As(err, &ee):
		return LoginMissing, msg, "install " + filepath.Base(ee.Name) + " and sign in"
	case errors.As(err, &ge) && (ge.Status == 401 || ge.Status == 403):
		return LoginDenied, msg, "ask a tenant admin to grant Reports.Read.All with admin consent and a reporting role such as Reports Reader"
	case billing.Transient(err):
		return LoginError, msg, fix
	case strings.Contains(lower, "expired or needs reauth"), strings.Contains(lower, "reauthentication"), strings.Contains(lower, "token expired") && !strings.Contains(lower, "not "):
		return LoginExpired, msg, fix
	case strings.Contains(lower, "not logged in"), strings.Contains(lower, "not signed in"), strings.Contains(lower, "no current subscription"):
		return LoginMissing, msg, fix
	case strings.Contains(lower, "missing the"), strings.Contains(lower, "can't read"), strings.Contains(lower, "can't see"),
		strings.Contains(lower, "denied"), strings.Contains(lower, "permission"):
		return LoginDenied, msg, fix
	}
	return LoginError, msg, fix
}

func Dir(dataDir string) string { return filepath.Join(dataDir, "reconcile") }

func LatestFile(dataDir string) string { return filepath.Join(Dir(dataDir), "latest.json") }

func Save(dataDir string, s Snapshot) (string, error) {
	dir := Dir(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	dated := filepath.Join(dir, s.Generated.UTC().Format("2006-01-02")+".json")
	for _, p := range []string{dated, LatestFile(dataDir)} {
		if err := writeAtomic(p, b); err != nil {
			return "", err
		}
	}
	return dated, nil
}

func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func Load(path string) (Snapshot, error) {
	var s Snapshot
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
