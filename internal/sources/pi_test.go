package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-usage/internal/usage"
)

func TestCollectPi(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "--tmp-work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"session","version":3,"id":"sess-subq-1","timestamp":"2026-12-06T12:00:00.000Z","cwd":"/tmp/work"}
{"type":"session_info","id":"i1","timestamp":"2026-12-06T12:00:01.000Z","name":"Analyze logs with SubQ"}
{"type":"model_change","id":"m1","timestamp":"2026-12-06T12:00:01.000Z","provider":"subq","modelId":"subq-savant-1.4"}
{"type":"message","id":"u1","timestamp":"2026-12-06T12:00:02.000Z","message":{"role":"user","content":[{"type":"text","text":"Summarize the failure"}],"timestamp":1796558402000}}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","stopReason":"toolUse","content":[{"type":"toolCall","name":"edit","arguments":{"path":"/tmp/work/main.go"}},{"type":"toolCall","name":"bash","arguments":{"command":"go test ./..."}}],"usage":{"input":1000,"output":250,"cacheRead":400,"cacheWrite":100,"totalTokens":1750}}}
{"type":"message","id":"a2","timestamp":"2026-12-06T12:00:08.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","stopReason":"error","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0}}}
`
	p := filepath.Join(dir, "2026-12-06T12-00-00-000Z_sess-subq-1.jsonl")
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectPi(agg, home, nil)
	if st.Status != "ok" || st.Requests != 1 {
		t.Fatalf("status = %+v, want ok with 1 request", st)
	}
	rows := agg.Rows()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Tool != usage.ToolPi || r.Profile != "subq" || r.Model != "subq-savant-1.4" {
		t.Fatalf("row key = %+v", r.Key)
	}
	if r.Input != 1500 || r.Cached != 400 || r.CacheWrite != 100 || r.Output != 250 || r.Total != 1750 {
		t.Fatalf("metrics = %+v", r.Metrics)
	}
	sessions := agg.SessionRows(true)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	s := sessions[0]
	if s.ID != "sess-subq-1" || s.Title != "Analyze logs with SubQ" || s.Path != "/tmp/work" {
		t.Fatalf("session = %+v", s)
	}
	if s.Detail == nil || len(s.Detail.Prompts) != 1 || len(s.Detail.Commands) != 1 || s.Detail.FilesTotal != 1 {
		t.Fatalf("detail = %+v", s.Detail)
	}
}

func TestCollectPiMissing(t *testing.T) {
	agg := usage.NewAggregator(time.Time{}, usage.Daily)
	st := CollectPi(agg, filepath.Join(t.TempDir(), "absent"), nil)
	if st.Status != "not found" {
		t.Fatalf("status = %+v, want not found", st)
	}
}

func TestCollectPiForkSkipsInheritedTurns(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "--tmp-work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	parentPath := filepath.Join(dir, "2026-12-06T12-00-00-000Z_parent-1.jsonl")
	parent := `{"type":"session","version":3,"id":"parent-1","timestamp":"2026-12-06T12:00:00.000Z","cwd":"/tmp/work"}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","usage":{"input":1000,"output":200,"cacheRead":0,"cacheWrite":0,"totalTokens":1200}}}
`
	fork := `{"type":"session","version":3,"id":"fork-2","timestamp":"2026-12-06T12:05:00.000Z","cwd":"/tmp/work","parentSession":"` + parentPath + `"}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","usage":{"input":1000,"output":200,"cacheRead":0,"cacheWrite":0,"totalTokens":1200}}}
{"type":"message","id":"a2","timestamp":"2026-12-06T12:05:10.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","usage":{"input":500,"output":100,"cacheRead":200,"cacheWrite":0,"totalTokens":800}}}
`
	if err := os.WriteFile(parentPath, []byte(parent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-06T12-05-00-000Z_fork-2.jsonl"), []byte(fork), 0o600); err != nil {
		t.Fatal(err)
	}

	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectPi(agg, home, nil)
	if st.Status != "ok" || st.Requests != 2 {
		t.Fatalf("status = %+v, want ok with 2 requests", st)
	}
	rows := agg.Rows()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Requests != 2 || r.Input != 1700 || r.Cached != 200 || r.Output != 300 || r.Total != 2000 || r.Sessions != 2 {
		t.Fatalf("row = %+v, want 2 reqs / 2 sessions / 2000 total", r)
	}
}

func TestCollectPiMultiProvider(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "--tmp-work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"session","version":3,"id":"multi-1","timestamp":"2026-12-06T12:00:00.000Z","cwd":"/tmp/work"}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"fleet-local","model":"qwen3-coder-30b","usage":{"input":400,"output":100,"cacheRead":0,"cacheWrite":0,"totalTokens":500}}}
{"type":"context_edit","id":"ce1","timestamp":"2026-12-06T12:00:06.000Z"}
{"type":"message","id":"a2","timestamp":"2026-12-06T12:00:10.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","usage":{"input":800,"output":200,"cacheRead":100,"cacheWrite":0,"totalTokens":1100}}}
`
	if err := os.WriteFile(filepath.Join(dir, "2026-12-06T12-00-00-000Z_multi-1.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectPi(agg, home, nil)
	if st.Status != "ok" || st.Requests != 2 {
		t.Fatalf("status = %+v, want ok with 2 requests", st)
	}
	if len(agg.Rows()) != 2 || len(agg.SessionRows(false)) != 2 {
		t.Fatalf("rows=%d sessions=%d, want 2 each", len(agg.Rows()), len(agg.SessionRows(false)))
	}
}

func TestCollectPiReasoningDedupeAndTruncatedLine(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "--tmp-work--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"session","version":3,"id":"sess-reas","timestamp":"2026-12-06T12:00:00.000Z","cwd":"/tmp/work"}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","stopReason":"toolUse","usage":{"input":4752,"output":1540,"cacheRead":39680,"cacheWrite":0,"reasoning":1031,"totalTokens":45972}}}
{"type":"message","id":"a1","timestamp":"2026-12-06T12:00:05.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","stopReason":"toolUse","usage":{"input":4752,"output":1540,"cacheRead":39680,"cacheWrite":0,"reasoning":1031,"totalTokens":45972}}}
{"type":"message","id":"a2","timestamp":"2026-12-06T12:00:10.000Z","message":{"role":"assistant","provider":"subq","model":"subq-savant-1.4","stopReason":"aborted","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"reasoning":0,"totalTokens":0}}}
{"type":"message","id":"a3","truncated":`
	if err := os.WriteFile(filepath.Join(dir, "2026-12-06T12-00-00-000Z_sess-reas.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}

	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectPi(agg, home, nil)
	if st.Status != "ok" || st.Requests != 1 || len(st.Errors) != 0 {
		t.Fatalf("status = %+v, want ok with 1 request and 0 errors", st)
	}
	rows := agg.Rows()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[0]
	if r.Input != 44432 || r.Cached != 39680 || r.Output != 1540 || r.Reasoning != 1031 || r.Total != 45972 {
		t.Fatalf("metrics = %+v, want reasoning=1031", r.Metrics)
	}
}

func TestPiHomesIncludesExtrasOnce(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	o := Options{PiHome: a, PiExtra: []string{b, a, ""}}
	if got := o.PiHomes(); len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("PiHomes = %v", got)
	}
}
