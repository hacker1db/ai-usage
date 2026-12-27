package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"ai-usage/internal/usage"
)

func TestCollectCopilotAccuracyAndFallbacks(t *testing.T) {
	if _, err := os.Stat(SQLitePath); err != nil {
		t.Skip("sqlite3 not available")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "session-store.db")
	sqliteExec(t, db, `
		CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT, repository TEXT, branch TEXT, summary TEXT);
		CREATE TABLE turns (session_id TEXT, turn_index INTEGER, user_message TEXT);
		CREATE TABLE session_files (session_id TEXT, file_path TEXT, tool_name TEXT);
		CREATE TABLE session_refs (session_id TEXT, ref_type TEXT, ref_value TEXT);
		CREATE TABLE assistant_usage_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT NOT NULL,
			model TEXT,
			copilot_usage_model TEXT,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			reasoning_tokens INTEGER,
			total_nano_aiu INTEGER,
			created_at TEXT,
			event_id TEXT
		);
		INSERT INTO sessions VALUES ('s-db', '/tmp/repo', 'org/repo', 'main', 'Fix bug');
		INSERT INTO sessions VALUES ('s-state', '/tmp/repo', 'org/repo', 'main', 'Aborted turn');
		INSERT INTO assistant_usage_events (session_id, model, copilot_usage_model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, total_nano_aiu, created_at, event_id) VALUES
			('s-db', 'mai-code-1.1-flash', NULL, 18000, 120, 1000, 0, 60, 350000000, '2026-12-01 12:00:00', 'evt-1'),
			('s-db', 'mai-code-1.1-flash', NULL, 18000, 120, 1000, 0, 60, 350000000, '2026-12-01 12:00:00', 'evt-1'),
			('s-db', '', 'gpt-6-luna', 10000, 50, 0, 9000, 0, 200000000, '2026-12-01T12:05:00Z', 'evt-2'),
			('s-db', 'gpt-6-luna', NULL, NULL, NULL, NULL, NULL, NULL, NULL, '2026-12-01T12:06:00Z', 'evt-null');
	`)

	write(t, filepath.Join(dir, "session-state", "s-db", "events.jsonl"),
		`{"type":"session.shutdown","timestamp":"2026-12-01T12:10:00Z","data":{"modelMetrics":{"mai-code-1.1-flash":{"usage":{"inputTokens":18000,"outputTokens":120,"cacheReadTokens":1000,"cacheWriteTokens":0,"reasoningTokens":60},"totalNanoAiu":350000000}}}}`,
	)
	write(t, filepath.Join(dir, "session-state", "s-state", "events.jsonl"),
		`{"type":"session.shutdown","timestamp":"2026-12-01T13:00:00Z","data":{"modelMetrics":{"gpt-5-mini":{"usage":{"inputTokens":5000,"outputTokens":200,"cacheReadTokens":0,"cacheWriteTokens":0,"reasoningTokens":150},"totalNanoAiu":500000000}}}}`,
	)

	cutoff := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	agg := usage.NewAggregator(cutoff, usage.Daily)
	st := CollectCopilot(agg, db)
	if st.Status != "ok" || st.Requests != 3 {
		t.Fatalf("status = %+v, want ok with 3 requests", st)
	}
	byModel := map[string]usage.Row{}
	for _, r := range agg.Rows() {
		byModel[r.Model] = r
	}
	if len(byModel) != 3 {
		t.Fatalf("models = %+v, want 3 distinct models", byModel)
	}
	if m := byModel["mai-code-1.1-flash"]; m.Requests != 1 || m.Input != 18000 || m.Cached != 1000 || m.Output != 120 || m.Reasoning != 60 {
		t.Errorf("mai-code-1.1-flash = %+v", m)
	}
	if m := byModel["gpt-6-luna"]; m.Requests != 1 || m.Input != 10000 || m.CacheWrite != 9000 || m.Output != 50 {
		t.Errorf("gpt-6-luna = %+v", m)
	}
	if m := byModel["gpt-5-mini"]; m.Requests != 1 || m.Input != 5000 || m.Output != 200 || m.Reasoning != 150 || m.CopilotAIU != 0.5 {
		t.Errorf("gpt-5-mini = %+v", m)
	}
}

func TestCollectCopilotLegacySchema(t *testing.T) {
	if _, err := os.Stat(SQLitePath); err != nil {
		t.Skip("sqlite3 not available")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "session-store.db")
	sqliteExec(t, db, `
		CREATE TABLE sessions (id TEXT PRIMARY KEY, cwd TEXT, repository TEXT, branch TEXT, summary TEXT);
		CREATE TABLE assistant_usage_events (
			session_id TEXT NOT NULL,
			model TEXT NOT NULL,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			reasoning_tokens INTEGER,
			total_nano_aiu INTEGER,
			created_at TEXT
		);
		INSERT INTO sessions VALUES ('s1', '/tmp/r', 'o/r', 'main', 'Legacy');
		INSERT INTO assistant_usage_events VALUES ('s1', 'gpt-6-luna', 1000, 100, 200, 0, 20, 100000000, '2026-12-01T10:00:00Z');
	`)
	agg := usage.NewAggregator(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	st := CollectCopilot(agg, db)
	if st.Status != "ok" || st.Requests != 1 {
		t.Fatalf("status = %+v, want ok with 1 request", st)
	}
}
