package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/m365"
	"ai-usage/internal/usage"
)

var testNow = time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)

func testWindow() Window { return LastDays(testNow, 30) }

func cliErr(name, stderr string) error {
	return &billing.CLIError{Name: name, Stderr: stderr, Err: errors.New("exit status 1")}
}

func localRow(tool, profile, model string, at time.Time, in, out int64) usage.Row {
	return usage.Row{Key: usage.Key{Bucket: at.Local().Format("2006-01-02T15") + ":00", Tool: tool, Profile: profile, Model: model},
		Metrics: usage.Metrics{Requests: 1, Input: in, Output: out, Total: in + out}}
}

func TestWindowIsCompleteUTCDays(t *testing.T) {
	w := testWindow()
	if w.Start.Format(time.RFC3339) != "2026-11-18T00:00:00Z" || w.End.Format(time.RFC3339) != "2026-12-18T00:00:00Z" {
		t.Fatalf("window %v", w)
	}
	if got := strings.Join(w.Months(), ","); got != "2026-11,2026-12" {
		t.Fatalf("months %s", got)
	}
	if len(w.Days()) != 30 {
		t.Fatalf("days %d", len(w.Days()))
	}
}

func TestLocalSumUsesUTCWindow(t *testing.T) {
	w := testWindow()
	l := NewLocal([]usage.Row{
		localRow(usage.ToolGateway, "gemini", "gemini-x", w.Start.Add(-time.Minute), 1000, 1000),
		localRow(usage.ToolGateway, "gemini", "gemini-x", w.Start.Add(30*time.Minute), 10, 2),
		localRow(usage.ToolGateway, "gemini", "gemini-x", w.End.Add(-30*time.Minute), 5, 1),
		localRow(usage.ToolGateway, "gemini", "gemini-x", w.End.Add(30*time.Minute), 1000, 1000),
		localRow(usage.ToolClaude, "personal", "claude-x", w.Start.Add(time.Hour), 7, 7),
	})
	s := l.Sum(w, func(k usage.Key) bool { return k.Tool == usage.ToolGateway })
	if s.Metrics.Input != 15 || s.Metrics.Output != 3 {
		t.Fatalf("sum %+v", s.Metrics)
	}
	if s.ByDay[w.Start.Format("2006-01-02")]["gemini-x"].Input != 10 {
		t.Fatalf("by day %+v", s.ByDay)
	}
}

func TestMetricErrorsAndStatus(t *testing.T) {
	m := Metric{Name: MetricInput, Truth: 100, Collected: 90}
	if m.AbsError() != 10 || m.RelError() != 0.1 || !m.Drifted() {
		t.Fatalf("%+v", m)
	}
	if (Metric{Name: MetricCost, Truth: 0, Collected: 0.004}).Drifted() {
		t.Fatal("sub-cent cost difference counted as drift")
	}
	if (Metric{Truth: 0, Collected: 5}).RelError() != 1 {
		t.Fatal("collected without truth must be 100% error")
	}
	if s := (Result{Login: LoginExpired, Metrics: []Metric{m}}).Status(); s != StatusBlocked {
		t.Fatalf("status %s", s)
	}
	if s := (Result{Login: LoginOK, Metrics: []Metric{{Truth: 1000, Collected: 1005}}}).Status(); s != StatusMatch {
		t.Fatalf("status %s", s)
	}
	snap := Snapshot{WindowStart: "2026-11-18", WindowEnd: "2026-12-17",
		Results: []Result{{Source: "s", Profile: "p", Login: LoginOK, Metrics: []Metric{m}}}}
	rows := snap.Rows()
	b, _ := json.Marshal(rows[0])
	for _, k := range []string{"source", "profile", "model", "window_start", "window_end", "metric", "truth", "collected", "abs_error", "rel_error"} {
		if !strings.Contains(string(b), `"`+k+`"`) {
			t.Fatalf("row %s lacks %s", b, k)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want Login
	}{
		{&billing.Error{Msg: "gh is not logged in to github.com (or its token expired)", Fix: "gh auth login -h github.com"}, LoginMissing},
		{&billing.Error{Msg: "the Azure CLI sign-in expired or needs reauthentication", Fix: "az login"}, LoginExpired},
		{&billing.Error{Msg: "the gh token for x is missing the \"user\" scope"}, LoginDenied},
		{&m365.GraphError{Status: 403, Msg: "Forbidden"}, LoginDenied},
		{&billing.Error{Msg: "rate limited", Retry: true}, LoginError},
		{errors.New("boom"), LoginError},
	}
	for _, c := range cases {
		if got, _, _ := Classify(c.err); got != c.want {
			t.Errorf("%v: got %s want %s", c.err, got, c.want)
		}
	}
}

func ghRun(usageJSON string, fail error) billing.Run {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		if fail != nil {
			return nil, fail
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "--include /user") {
			return []byte("HTTP/2.0 200 OK\r\nX-Oauth-Scopes: repo, user\r\n\r\n{\"login\":\"someone\"}"), nil
		}
		return []byte(usageJSON), nil
	}
}

func TestCopilotComparesWindowedBilledUsage(t *testing.T) {
	items := `{"usageItems":[
		{"date":"2026-11-10T01:00:00Z","product":"copilot","sku":"Copilot AI Credits","unitType":"ai-credits","quantity":500,"grossAmount":5,"netAmount":0},
		{"date":"2026-11-20T01:00:00Z","product":"copilot","sku":"Copilot AI Credits","unitType":"ai-credits","quantity":100,"grossAmount":1,"netAmount":0},
		{"date":"2026-11-21T01:00:00Z","product":"actions","sku":"Linux","unitType":"minutes","quantity":9,"grossAmount":9,"netAmount":9}]}`
	w := testWindow()
	l := NewLocal([]usage.Row{{Key: usage.Key{Bucket: w.Start.Add(48*time.Hour).Local().Format("2006-01-02T15") + ":00", Tool: usage.ToolCopilot, Profile: "p", Model: "m"},
		Metrics: usage.Metrics{Requests: 3}, CopilotAIU: 90}})
	res := Copilot{Run: ghRun(items, nil)}.Fetch(context.Background(), w, l)
	if len(res) != 1 || res[0].Login != LoginOK {
		t.Fatalf("%+v", res)
	}
	got := map[string]Metric{}
	for _, m := range res[0].Metrics {
		got[m.Name] = m
	}
	cost := got[MetricCost]
	credits := got[MetricCredits]
	if cost.Truth != 2 || credits.Truth != 200 || credits.Collected != 90 || cost.Collected != 0.9 {
		t.Fatalf("metrics %+v", got)
	}

	res = Copilot{Run: ghRun("", cliErr("gh", "HTTP 401: Bad credentials\nTry authenticating with:  gh auth login"))}.Fetch(context.Background(), w, l)
	if res[0].Login != LoginMissing || res[0].Fix != "gh auth login -h github.com" || res[0].Status() != StatusBlocked {
		t.Fatalf("expired gh login: %+v", res[0])
	}
}

func monitoringServer(t *testing.T, status int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gtok" {
			w.WriteHeader(401)
			return
		}
		if status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"Permission denied"}}`))
			return
		}
		f := r.URL.Query().Get("filter")
		point := func(day string, v string) string {
			return `{"interval":{"startTime":"` + day + `T00:00:00Z","endTime":"` + day + `T00:00:00Z"},"value":{"int64Value":"` + v + `"}}`
		}
		switch {
		case strings.Contains(f, "paid_tier_input"):
			if r.URL.Query().Get("pageToken") == "" {
				_, _ = w.Write([]byte(`{"timeSeries":[{"metric":{"labels":{"model":"gemini-x","limit_name":"PerModelPerMinute"}},"points":[` + point("2026-11-29", "2648") + `]}],"nextPageToken":"p2"}`))
				return
			}
			_, _ = w.Write([]byte(`{"timeSeries":[{"metric":{"labels":{"model":"gemini-x","limit_name":"PerModelPerMinutePerUser"}},"points":[` + point("2026-11-29", "2648") + `]}]}`))
		case strings.Contains(f, "free_tier_input"):
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"Cannot find metric(s) that match type"}}`))
		case strings.Contains(f, "output_token_count"):
			_, _ = w.Write([]byte(`{"timeSeries":[{"metric":{"labels":{"model":"gemini-x","thinking_enabled":"true"}},"points":[` + point("2026-11-29", "800") + `]},{"metric":{"labels":{"model":"gemini-x","thinking_enabled":"false"}},"points":[` + point("2026-11-29", "93") + `]}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func gcloudRun(fail error) billing.Run {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		if fail != nil {
			return nil, fail
		}
		switch {
		case args[0] == "auth":
			return []byte("gtok\n"), nil
		case args[0] == "projects":
			return []byte("proj-one\nproj-two\n"), nil
		case args[0] == "services" && strings.Contains(strings.Join(args, " "), "proj-two"):
			return []byte("generativelanguage.googleapis.com\nmonitoring.googleapis.com\n"), nil
		case args[0] == "services":
			return []byte("compute.googleapis.com\n"), nil
		}
		return nil, errors.New("unexpected " + name)
	}
}

func TestGeminiDedupesQuotaSeriesAndFindsGaps(t *testing.T) {
	srv := monitoringServer(t, 200)
	w := testWindow()
	local := NewLocal([]usage.Row{localRow(usage.ToolGateway, "gemini", "gemini-x", time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC), 600, 93)})
	res := Gemini{Run: gcloudRun(nil), Base: srv.URL, GatewayLog: "~/gw.log"}.Fetch(context.Background(), w, local)
	if len(res) != 1 || res[0].Login != LoginOK {
		t.Fatalf("%+v", res)
	}
	got := map[string]Metric{}
	for _, m := range res[0].Metrics {
		got[m.Name] = m
	}
	if got[MetricInput].Truth != 2648 || got[MetricOutput].Truth != 893 || got[MetricInput].Collected != 600 {
		t.Fatalf("metrics %+v", got)
	}
	if len(res[0].Gaps) != 1 || res[0].Gaps[0] != (Gap{Date: "2026-11-28", Model: "gemini-x", Input: 2048, Output: 800}) {
		t.Fatalf("gaps %+v", res[0].Gaps)
	}

	denied := Gemini{Run: gcloudRun(nil), Base: monitoringServer(t, 403).URL}.Fetch(context.Background(), w, local)
	if denied[0].Login != LoginDenied || !strings.Contains(denied[0].Fix, "monitoring.viewer") {
		t.Fatalf("denied %+v", denied[0])
	}
	expired := Gemini{Run: gcloudRun(cliErr("gcloud", "ERROR: (gcloud.projects.list) There was a problem refreshing your current auth tokens: Reauthentication required.")), Base: srv.URL}.Fetch(context.Background(), w, local)
	if expired[0].Login != LoginExpired || expired[0].Fix != "gcloud auth login" {
		t.Fatalf("expired %+v", expired[0])
	}
}

const testSub = "12345678-1234-1234-1234-123456789abc"

func azRun(t *testing.T, fail error) billing.Run {
	res := "/subscriptions/" + testSub + "/resourceGroups/g/providers/Microsoft.CognitiveServices/accounts/one"
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		if fail != nil {
			return nil, fail
		}
		switch args[0] {
		case "graph":
			return []byte(`[{"id":"` + res + `","subscriptionId":"` + testSub + `"}]`), nil
		case "rest":
			row := `[1.5,20261117,"x","USD"]`
			if strings.Contains(strings.Join(args, " "), "2026-12-01T00:00:00Z") {
				row = `[2.5,20261201,"x","USD"]`
			}
			return []byte(`{"properties":{"columns":[{"name":"PreTaxCost"},{"name":"UsageDate"},{"name":"ResourceId"},{"name":"Currency"}],"rows":[` + row + `]}}`), nil
		case "monitor":
			if !strings.Contains(strings.Join(args, " "), res) {
				t.Fatalf("metrics for wrong resource: %v", args)
			}
			return []byte(`{"value":[{"name":{"value":"InputTokens"},"timeseries":[{"data":[{"total":1000},{"total":500},{}]}]},{"name":{"value":"OutputTokens"},"timeseries":[{"data":[{"total":40}]}]}]}`), nil
		}
		return nil, errors.New("unexpected az " + args[0])
	}
}

func TestAzureComparesCostAndMonitorTokens(t *testing.T) {
	w := testWindow()
	local := NewLocal([]usage.Row{localRow(usage.ToolClaude, FoundryProfile, "claude-unpriced", w.Start.Add(time.Hour), 1500, 40)})
	res := Azure{Run: azRun(t, nil)}.Fetch(context.Background(), w, local)
	if len(res) != 1 || res[0].Login != LoginOK {
		t.Fatalf("%+v", res)
	}
	got := map[string]Metric{}
	for _, m := range res[0].Metrics {
		got[m.Name] = m
	}
	if got[MetricInput].Truth != 1500 || got[MetricOutput].Truth != 40 || got[MetricCost].Truth != 2.5 {
		t.Fatalf("metrics %+v", got)
	}
	if res[0].Status() != StatusDrift {
		t.Fatalf("billed cost without a local estimate must show as drift: %s", res[0].Status())
	}

	expired := Azure{Run: azRun(t, cliErr("az", "ERROR: AADSTS9002313: Invalid request.\nRun the command below to authenticate interactively; additional arguments may be added as needed:\naz logout\naz login --tenant \"t\"\n"))}.Fetch(context.Background(), w, local)
	if expired[0].Login != LoginExpired || !strings.Contains(expired[0].Fix, "az login") {
		t.Fatalf("expired %+v", expired[0])
	}
}

func TestM365ComparesStoreWithGraph(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		date := strings.TrimSuffix(p[strings.Index(p, "(date=")+len("(date="):], ")")
		if date > "2026-12-15" {
			_, _ = w.Write([]byte(`{"value":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":[{"reportRefreshDate":"2026-12-15","reportSelectedDate":"` + date + `","userPrincipalName":"me@x","allAppsCopilotActionCount":2}]}`))
	}))
	defer srv.Close()
	store := filepath.Join(t.TempDir(), "m365.json")
	s := m365.Store{UPN: "me@x", Days: map[string]m365.Day{"2026-12-15": {Date: "2026-12-15", Actions: 2}}}
	if err := s.Save(store); err != nil {
		t.Fatal(err)
	}
	p := M365{Client: &m365.Client{Base: srv.URL, Tokens: staticToken("t")}, Store: store, Now: func() time.Time { return testNow }}
	res := p.Fetch(context.Background(), testWindow(), Local{})
	m := res[0].Metrics[0]
	if res[0].Login != LoginOK || m.Collected != 2 || m.Truth <= m.Collected || res[0].Status() != StatusDrift {
		t.Fatalf("%+v", res[0])
	}

	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer forbidden.Close()
	p.Client = &m365.Client{Base: forbidden.URL, Tokens: staticToken("t")}
	res = p.Fetch(context.Background(), testWindow(), Local{})
	if res[0].Login != LoginDenied || !strings.Contains(res[0].Fix, "Reports.Read.All") {
		t.Fatalf("%+v", res[0])
	}
}

type staticToken string

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }

func TestSaveIsIdempotentPerDay(t *testing.T) {
	dir := t.TempDir()
	snap := Snapshot{Generated: testNow, WindowStart: "2026-11-18", WindowEnd: "2026-12-17",
		Results: []Result{{Source: "a", Login: LoginOK}}}
	p1, err := Save(dir, snap)
	if err != nil {
		t.Fatal(err)
	}
	snap.Results[0].Source = "b"
	p2, err := Save(dir, snap)
	if err != nil || p1 != p2 {
		t.Fatalf("%s %s %v", p1, p2, err)
	}
	entries, _ := os.ReadDir(Dir(dir))
	if len(entries) != 2 {
		t.Fatalf("want dated file and latest.json, got %d entries", len(entries))
	}
	got, err := Load(LatestFile(dir))
	if err != nil || got.Results[0].Source != "b" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestUnreachableReportsLocalOnly(t *testing.T) {
	w := testWindow()
	l := NewLocal([]usage.Row{localRow(usage.ToolClaude, "personal", "claude-x", w.Start.Add(time.Hour), 10, 5),
		localRow(usage.ToolClaude, FoundryProfile, "claude-x", w.Start.Add(time.Hour), 99, 99)})
	res := Unreachable{}.Fetch(context.Background(), w, l)
	if res[0].Source != "claude-subscription" || res[0].LocalTokens != 15 || res[0].Status() != StatusUnreachable {
		t.Fatalf("%+v", res[0])
	}
}
