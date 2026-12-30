package accuracy

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"ai-usage/internal/sources"
	"ai-usage/internal/usage"
)

func fixtures(t *testing.T) sources.Options {
	t.Helper()
	o := sources.Options{Claude: []sources.ClaudeDir{{Path: "testdata/claude", Label: "personal"}}, CodexHome: "testdata/codex", PiHome: "testdata/pi", GatewayLog: "testdata/gateway/requests.jsonl", ProxyLog: "testdata/foundry-proxy/requests.jsonl", M365Store: "testdata/m365/store.json"}
	if _, err := os.Stat("/usr/bin/sqlite3"); err != nil {
		return o
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "conversations"), 0700); err != nil {
		t.Fatal(err)
	}
	o.AntigravityHome = dir
	o.CopilotDB = filepath.Join(dir, "events.db")
	for file, db := range map[string]string{"copilot/events.sql": o.CopilotDB, "antigravity/conversation.sql": filepath.Join(dir, "conversations", "conversation.db")} {
		b, err := os.ReadFile(filepath.Join("testdata", file))
		if err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("/usr/bin/sqlite3", db, string(b)).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	return o
}

func TestDailyTruth(t *testing.T) {
	prev := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = prev })
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	o := fixtures(t)
	rows, _, err := Run(o, start, start.AddDate(0, 0, 2), true)
	if err != nil {
		t.Fatal(err)
	}
	type totals struct{ requests, input, read, write, long, output, reasoning float64 }
	want := map[string]totals{
		"claude-code/personal/claude-opus-5-5/2024-01-01": {1, 38, 20, 8, 3, 12, 7},
		"claude-code/personal/claude-opus-5-5/2024-01-02": {1, 4, 0, 0, 0, 2, 0},
		"codex/personal-chatgpt/gpt-6.2-sol/2024-01-01":   {1, 80, 35, 0, 0, 9, 3},
		"codex/personal-chatgpt/gpt-6.2-sol/2024-01-02":   {3, 32, 5, 0, 0, 7, 1},
		"codex/work-foundry/gpt-6.2-sol/2024-01-01":       {1, 70, 0, 0, 0, 7, 2},
		"pi/subq/subq-savant-1.4/2024-01-01":              {1, 22, 4, 0, 0, 12, 10},
		"ai-gateway/api/gpt-6.3-astra/2024-01-01":         {1, 300000, 100000, 0, 0, 20, 12},
		"foundry-proxy/agent/claude-opus-5-5/2024-01-01":  {1, 50, 20, 10, 0, 9, 0},
		"m365-copilot/work-m365/m365-copilot/2024-01-01":  {4, 0, 0, 0, 0, 0, 0},
	}
	if o.CopilotDB != "" {
		want["copilot/github-copilot/test/2024-01-01"] = totals{1, 30, 5, 3, 0, 6, 4}
		want["antigravity/google/gemini-4-neon/2024-01-01"] = totals{1, 26, 10, 2, 0, 8, 6}
	}
	got := map[string]map[string]float64{}
	for _, r := range rows {
		if r.Profile == "*" {
			continue
		}
		k := r.Source + "/" + r.Profile + "/" + r.Model + "/" + r.Start
		if got[k] == nil {
			got[k] = map[string]float64{}
		}
		got[k][r.Metric] = r.Truth
		if _, ok := want[k]; !ok && r.Truth != 0 {
			t.Errorf("extra truth %v", r)
		}
	}
	for k, v := range want {
		m := got[k]
		if x := (totals{m["requests"], m["input"], m["cached"], m["cache_write"], m["cache_write_1h"], m["output"], m["reasoning"]}); x != v || m["total"] != v.input+v.output {
			t.Errorf("%s got %+v want %+v", k, m, v)
		}
	}
	if o.CopilotDB != "" && got["copilot/github-copilot/test/2024-01-01"]["cost"] != .025 {
		t.Error("credit conversion")
	}
	if math.Abs(got["claude-code/personal/claude-opus-5-5/2024-01-01"]["cost"]-333e-6) > 1e-12 {
		t.Error("cache duration pricing")
	}
	if math.Abs(got["ai-gateway/api/gpt-6.3-astra/2024-01-01"]["cost"]-3.2812) > 1e-12 {
		t.Error("long context pricing")
	}
	if math.Abs(got["codex/work-foundry/gpt-6.2-sol/2024-01-01"]["cost"]-.00042) > 1e-12 {
		t.Error("priority pricing")
	}
}

func TestWeighted(t *testing.T) {
	k := usage.Key{Tool: "pi", Model: "example"}
	a := comparison{want: usage.Metrics{Input: 50, Cached: 20, Output: 10, Reasoning: 3, Total: 60, Requests: 1}, got: usage.Metrics{Input: 50, Cached: 10, Output: 10, Total: 60, Requests: 1}}
	a.score(k)
	if a.weighted != 26 {
		t.Fatal(a.weighted)
	}
	r := metric(k, "", "", "cached", 0, 4, 4)
	if r.Relative != nil || r.Absolute != 4 {
		t.Fatal(r)
	}
	b, err := json.Marshal(r)
	var shape map[string]any
	if err != nil || json.Unmarshal(b, &shape) != nil || len(shape) != 10 {
		t.Fatalf("%s %v", b, err)
	}
	if _, flags, ok := reference(event{model: "example"}); ok || !slices.Contains(flags, "unknown_reference") {
		t.Fatal(flags)
	}
}

func TestPartialTailAndLiveFileGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live.jsonl")
	b, err := os.ReadFile("testdata/claude/projects/subagents/helper.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, []byte(`{"type":"assistant","timestamp":`)...), 0600); err != nil {
		t.Fatal(err)
	}
	l := ledger{events: map[string]event{}, files: map[string]os.FileInfo{}}
	if err := l.walk(dir, ".", ".jsonl", func(file string) error { return l.messages(file, "test", false) }); err != nil || len(l.events) != 1 || !l.unchanged() {
		t.Fatalf("tail lost a complete record: %v", err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if l.unchanged() {
		t.Fatal("missed truncation")
	}
}

func TestPricesAtBoundary(t *testing.T) {
	for _, tc := range []struct {
		n   int64
		usd float64
	}{{100000, .001}, {100001, .00500005}} {
		v, flags, ok := reference(event{model: "claude-haiku-5-5", Metrics: usage.Metrics{Input: tc.n, Cached: tc.n}})
		if !ok || math.Abs(v-tc.usd) > 1e-12 || slices.Contains(flags, "long_context") != (tc.n > 100000) {
			t.Fatalf("input %d: %g %v", tc.n, v, flags)
		}
	}
}

func TestMalformedInteriorLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rows")
	if err := os.WriteFile(path, []byte("{\n{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if lines(path, func(messageLine) {}) == nil {
		t.Error("accepted malformed record")
	}
}

func TestBill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bill")
	if err := os.WriteFile(path, []byte(`{"provider":"azure-foundry","month":"2024-01","items":[{"currency":"USD","net_amount":3.25}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	rows := []Row{{Profile: "work-foundry", Metric: "cost", Truth: 5}, {Profile: "personal", Metric: "cost", Truth: 10}}
	r, err := Bill(path, start, start.AddDate(0, 1, 0), rows)
	if err != nil || r.Absolute != 1.75 || r.Truth != 5 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := Bill(path, start, start.AddDate(0, 0, 2), rows); err == nil {
		t.Fatal("partial month")
	}
}

func TestLongContextRowsShareTheModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "projects"), 0700); err != nil {
		t.Fatal(err)
	}
	log := `{"type":"assistant","timestamp":"2024-01-01T12:00:00Z","message":{"id":"short","model":"claude-haiku-5-5","usage":{"input_tokens":100000,"output_tokens":10}}}
{"type":"assistant","timestamp":"2024-01-01T12:00:00Z","message":{"id":"long","model":"claude-haiku-5-5","usage":{"input_tokens":100001,"output_tokens":10}}}
`
	if err := os.WriteFile(filepath.Join(dir, "projects", "a.jsonl"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.Local)
	rows, _, err := Run(sources.Options{Claude: []sources.ClaudeDir{{Path: dir, Label: "personal"}}, CodexHome: dir, AntigravityHome: dir}, start, start.AddDate(0, 0, 2), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, r := range rows {
		if r.Model != "claude-haiku-5-5" && r.Model != "*" {
			t.Errorf("unexpected model %q", r.Model)
		}
		if r.Absolute > 1e-9 {
			t.Errorf("%s %s: truth %v collected %v", r.Model, r.Metric, r.Truth, r.Collected)
		}
	}
}
