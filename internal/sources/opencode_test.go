package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-usage/internal/usage"
)

func TestCollectOpenCodeSQLiteV1V2AndDedupe(t *testing.T) {
	if _, err := os.Stat(SQLitePath); err != nil {
		t.Skip("sqlite3 not available")
	}
	home := t.TempDir()
	db := filepath.Join(home, "opencode.db")
	sqliteExec(t, db, `
		CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT, title TEXT, version TEXT);
		CREATE TABLE session_v2 (id TEXT PRIMARY KEY, directory TEXT, title TEXT, version TEXT);
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);
		CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, time_created INTEGER, data TEXT);
		INSERT INTO session VALUES ('s-old', '/tmp/proj-a', 'Old v0 session', '0.14.0');
		INSERT INTO session VALUES ('s-new', '/tmp/proj-b', 'New v1 session', '1.2.20');
		INSERT INTO session_v2 VALUES ('s-new', '/tmp/proj-b', 'New v1 session', '1.2.20');
		INSERT INTO session_v2 VALUES ('s-v2', '/tmp/proj-c', 'Only v2 session', '2.0.0');
		INSERT INTO message VALUES (
			'm-old-1', 's-old', 1796472000000,
			'{"role":"assistant","providerID":"opencode","modelID":"grok-code","time":{"created":1796472000000},"tokens":{"input":12000,"output":40,"reasoning":160,"cache":{"read":10000,"write":0}}}'
		);
		INSERT INTO message VALUES (
			'm-new-1', 's-new', 1796472060000,
			'{"role":"assistant","providerID":"anthropic","modelID":"claude-haiku-4-5","time":{"created":1796472060000},"tokens":{"total":14000,"input":1000,"output":500,"reasoning":0,"cache":{"read":12000,"write":500}}}'
		);
		INSERT INTO message VALUES (
			'm-zero', 's-new', 1796472070000,
			'{"role":"assistant","providerID":"anthropic","modelID":"claude-haiku-4-5","time":{"created":1796472070000},"tokens":{"input":0,"output":0,"reasoning":0,"cache":{"read":0,"write":0}}}'
		);
		INSERT INTO session_message VALUES (
			'm-new-1', 's-new', 'assistant', 1796472060000,
			'{"model":{"providerID":"anthropic","id":"claude-haiku-4-5"},"time":{"created":1796472060000},"tokens":{"input":1000,"output":500,"reasoning":0,"cache":{"read":12000,"write":500}}}'
		);
		INSERT INTO session_message VALUES (
			'm-v2-only', 's-v2', 'assistant', 1796472120000,
			'{"model":{"providerID":"opencode","id":"flint-40b-free"},"time":{"created":1796472120000},"tokens":{"input":9000,"output":30,"reasoning":0,"cache":{"read":1000,"write":0}}}'
		);
	`)

	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectOpenCode(agg, home)
	if st.Status != "ok" || st.Requests != 3 {
		t.Fatalf("status = %+v, want ok with 3 requests", st)
	}
	byKey := map[string]usage.Row{}
	for _, r := range agg.Rows() {
		if r.Tool != usage.ToolOpenCode {
			t.Fatalf("unexpected tool %q", r.Tool)
		}
		byKey[r.Profile+"|"+r.Model] = r
	}
	if len(byKey) != 3 {
		t.Fatalf("rows = %+v, want 3 distinct provider|model rows", byKey)
	}
	if g := byKey["opencode|grok-code"]; g.Input != 12000 || g.Cached != 10000 || g.Output != 200 || g.Reasoning != 160 || g.Total != 12200 {
		t.Errorf("grok-code = %+v, want input=12000 cached=10000 output=200 reasoning=160", g)
	}
	if a := byKey["anthropic|claude-haiku-4-5"]; a.Requests != 1 || a.Input != 13500 || a.Cached != 12000 || a.CacheWrite != 500 || a.Output != 500 || a.Total != 14000 {
		t.Errorf("claude-haiku-4-5 = %+v, want deduped 1 req input=13500", a)
	}
	if f := byKey["opencode|flint-40b-free"]; f.Requests != 1 || f.Input != 10000 || f.Cached != 1000 || f.Output != 30 {
		t.Errorf("flint-40b-free = %+v", f)
	}
	sessions := agg.SessionRows(false)
	if len(sessions) != 3 {
		t.Fatalf("sessions = %d, want 3", len(sessions))
	}
}

func TestCollectOpenCodeStorageFallbackAndMissing(t *testing.T) {
	agg := usage.NewAggregator(time.Time{}, usage.Daily)
	if st := CollectOpenCode(agg, filepath.Join(t.TempDir(), "missing")); st.Status != "not found" {
		t.Fatalf("missing status = %+v, want not found", st)
	}

	home := t.TempDir()
	msgDir := filepath.Join(home, "storage", "message", "ses-1")
	write(t, filepath.Join(msgDir, "msg-1.json"),
		`{"id":"msg-1","sessionID":"ses-1","role":"assistant","providerID":"anthropic","modelID":"claude-sonnet-4-5","time":{"created":1796472000000},"tokens":{"input":200,"output":80,"reasoning":0,"cache":{"read":800,"write":100}}}`,
	)
	agg2 := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectOpenCode(agg2, home)
	if st.Status != "ok" || st.Requests != 1 {
		t.Fatalf("storage status = %+v, want ok with 1 request", st)
	}
	rows := agg2.Rows()
	if len(rows) != 1 || rows[0].Input != 1100 || rows[0].Cached != 800 || rows[0].CacheWrite != 100 || rows[0].Output != 80 {
		t.Fatalf("storage rows = %+v", rows)
	}
}
