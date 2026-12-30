package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/usage"
)

const MonitoringBase = "https://monitoring.googleapis.com"

const geminiService = "generativelanguage.googleapis.com"

var (
	geminiInputMetrics = []string{
		geminiService + "/quota/generate_content_paid_tier_input_token_count/usage",
		geminiService + "/quota/generate_content_free_tier_input_token_count/usage",
	}
	geminiOutputMetric = geminiService + "/generate_content_usage_output_token_count"
	projectRE          = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
)

type Gemini struct {
	Run        billing.Run
	HTTP       *http.Client
	Base       string
	Projects   []string
	GatewayLog string
}

func (Gemini) Name() string { return "gemini" }

func (g Gemini) Fetch(ctx context.Context, w Window, l Local) []Result {
	base := Result{Source: "gemini-api", Authority: "Cloud Monitoring " + geminiService + " token metrics (gcloud sign-in)"}
	projects := g.Projects
	if len(projects) == 0 {
		var err error
		if projects, err = g.discover(ctx); err != nil {
			base.Login, base.Message, base.Fix = Classify(explainGcloud(err))
			return []Result{base}
		}
	}
	if len(projects) == 0 {
		base.Login = LoginOK
		base.Message = "no Google Cloud project visible to the gcloud account has the Gemini API enabled"
		return []Result{base}
	}
	tok, err := g.Run(ctx, "gcloud", "auth", "print-access-token")
	if err != nil {
		base.Login, base.Message, base.Fix = Classify(explainGcloud(err))
		return []Result{base}
	}
	token := strings.TrimSpace(string(tok))
	local := l.Sum(w, func(k usage.Key) bool {
		return k.Tool == usage.ToolGateway && strings.HasPrefix(strings.ToLower(k.Model), "gemini")
	})
	truthIn, truthOut := map[string]map[string]int64{}, map[string]map[string]int64{}
	for _, p := range projects {
		in, out, err := g.project(ctx, token, p, w)
		if err != nil {
			base.Login, base.Message, base.Fix = Classify(err)
			return []Result{base}
		}
		merge(truthIn, in)
		merge(truthOut, out)
	}
	r := base
	r.Profile = "api-projects"
	r.Login = LoginOK
	r.LocalTokens = local.Metrics.Total
	models := map[string]bool{}
	for _, m := range []map[string]map[string]int64{truthIn, truthOut} {
		for _, byModel := range m {
			for model := range byModel {
				models[model] = true
			}
		}
	}
	for model := range local.ByModel {
		models[model] = true
	}
	for _, model := range sortedKeys(models) {
		lm := local.ByModel[model]
		r.Metrics = append(r.Metrics,
			Metric{Name: MetricInput, Model: model, Truth: float64(total(truthIn, model)), Collected: float64(lm.Input)},
			Metric{Name: MetricOutput, Model: model, Truth: float64(total(truthOut, model)), Collected: float64(lm.Output)})
	}
	for _, day := range w.Days() {
		for _, model := range sortedKeys(models) {
			lm := local.ByDay[day][model]
			gap := Gap{Date: day, Model: model, Input: max(truthIn[day][model]-lm.Input, 0), Output: max(truthOut[day][model]-lm.Output, 0)}
			if gap.Input > 0 || gap.Output > 0 {
				r.Gaps = append(r.Gaps, gap)
			}
		}
	}
	if len(r.Gaps) > 0 && local.Metrics.Total == 0 {
		r.Message = "Google recorded Gemini API usage that no local log counted"
		if g.GatewayLog != "" {
			r.Message += "; the ai-gateway log " + g.GatewayLog + " is missing, so requests sent through it, or by any tool straight to the API, are uncounted"
		}
	}
	return []Result{r}
}

func merge(dst, src map[string]map[string]int64) {
	for day, byModel := range src {
		if dst[day] == nil {
			dst[day] = map[string]int64{}
		}
		for model, v := range byModel {
			dst[day][model] += v
		}
	}
}

func total(m map[string]map[string]int64, model string) int64 {
	var n int64
	for _, byModel := range m {
		n += byModel[model]
	}
	return n
}

func (g Gemini) discover(ctx context.Context) ([]string, error) {
	b, err := g.Run(ctx, "gcloud", "projects", "list", "--format=value(projectId)")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range strings.Fields(string(b)) {
		if !projectRE.MatchString(p) {
			continue
		}
		svc, err := g.Run(ctx, "gcloud", "services", "list", "--enabled", "--project", p, "--format=value(config.name)")
		if err != nil {
			continue
		}
		for _, s := range strings.Fields(string(svc)) {
			if s == geminiService {
				out = append(out, p)
				break
			}
		}
	}
	return out, nil
}

func (g Gemini) project(ctx context.Context, token, project string, w Window) (in, out map[string]map[string]int64, err error) {
	if !projectRE.MatchString(project) {
		return nil, nil, fmt.Errorf("invalid Google Cloud project id %q", project)
	}
	in = map[string]map[string]int64{}
	for _, mt := range geminiInputMetrics {
		series, err := g.series(ctx, token, project, mt, w)
		if err != nil {
			return nil, nil, err
		}
		merge(in, dedupeLimits(series))
	}
	series, err := g.series(ctx, token, project, geminiOutputMetric, w)
	if err != nil {
		return nil, nil, err
	}
	out = map[string]map[string]int64{}
	for _, s := range series {
		for day, v := range s.days {
			if out[day] == nil {
				out[day] = map[string]int64{}
			}
			out[day][s.model] += v
		}
	}
	return in, out, nil
}

type series struct {
	model string
	days  map[string]int64
}

func dedupeLimits(all []series) map[string]map[string]int64 {
	best := map[string]map[string]int64{}
	for _, s := range all {
		for day, v := range s.days {
			if best[day] == nil {
				best[day] = map[string]int64{}
			}
			if v > best[day][s.model] {
				best[day][s.model] = v
			}
		}
	}
	return best
}

func (g Gemini) series(ctx context.Context, token, project, metric string, w Window) ([]series, error) {
	base := g.Base
	if base == "" {
		base = MonitoringBase
	}
	hc := g.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	var out []series
	page := ""
	for n := 0; ; n++ {
		if n > 100 {
			return nil, errors.New("cloud monitoring pagination did not end")
		}
		q := url.Values{}
		q.Set("filter", `metric.type="`+metric+`"`)
		q.Set("interval.startTime", w.Start.Format(time.RFC3339))
		q.Set("interval.endTime", w.End.Format(time.RFC3339))
		q.Set("aggregation.alignmentPeriod", "86400s")
		q.Set("aggregation.perSeriesAligner", "ALIGN_SUM")
		if page != "" {
			q.Set("pageToken", page)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v3/projects/"+project+"/timeSeries?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound || (resp.StatusCode == http.StatusBadRequest && strings.Contains(string(body), "Cannot find metric")) {
			return out, nil
		}
		if resp.StatusCode != http.StatusOK {
			return nil, monitoringError(resp.StatusCode, body, project)
		}
		var raw struct {
			TimeSeries []struct {
				Metric struct {
					Labels map[string]string `json:"labels"`
				} `json:"metric"`
				Points []struct {
					Interval struct {
						End string `json:"endTime"`
					} `json:"interval"`
					Value struct {
						Int64 string `json:"int64Value"`
					} `json:"value"`
				} `json:"points"`
			} `json:"timeSeries"`
			Next string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, err
		}
		for _, ts := range raw.TimeSeries {
			s := series{model: ts.Metric.Labels["model"], days: map[string]int64{}}
			if s.model == "" {
				s.model = "unknown"
			}
			for _, p := range ts.Points {
				end, err := time.Parse(time.RFC3339Nano, p.Interval.End)
				if err != nil {
					return nil, fmt.Errorf("cloud monitoring point time %q: %w", p.Interval.End, err)
				}
				v, err := strconv.ParseInt(p.Value.Int64, 10, 64)
				if err != nil {
					return nil, fmt.Errorf("cloud monitoring point value %q: %w", p.Value.Int64, err)
				}
				s.days[end.Add(-time.Nanosecond).UTC().Format("2006-01-02")] += v
			}
			out = append(out, s)
		}
		if raw.Next == "" {
			return out, nil
		}
		page = raw.Next
	}
}

func monitoringError(status int, body []byte, project string) error {
	var e struct {
		Error struct{ Message string } `json:"error"`
	}
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	switch status {
	case http.StatusUnauthorized:
		return &billing.Error{Msg: "the gcloud sign-in expired or needs reauthentication: " + msg, Fix: "gcloud auth login"}
	case http.StatusForbidden:
		return &billing.Error{Msg: "your Google account can't read Cloud Monitoring for project " + project + ": " + msg,
			Fix: "ask a project owner for roles/monitoring.viewer on " + project}
	}
	return fmt.Errorf("cloud monitoring %d: %s", status, msg)
}

func explainGcloud(err error) error {
	var ce *billing.CLIError
	if !errors.As(err, &ce) {
		return err
	}
	out := strings.ToLower(ce.Stderr)
	switch {
	case strings.Contains(out, "reauthentication") || strings.Contains(out, "refreshing your current auth tokens") || strings.Contains(out, "invalid_grant"):
		return &billing.Error{Msg: "the gcloud sign-in expired or needs reauthentication", Fix: "gcloud auth login", Err: err}
	case strings.Contains(out, "do not currently have an active account") || strings.Contains(out, "gcloud auth login"):
		return &billing.Error{Msg: "gcloud is not signed in", Fix: "gcloud auth login", Err: err}
	}
	return err
}
