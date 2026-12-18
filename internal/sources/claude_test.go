package sources

import (
	"path/filepath"
	"testing"
	"time"

	"ai-usage/internal/pricing"
	"ai-usage/internal/usage"
)

func claudeAssistant(ts, session, id, req, model, usageJSON string) string {
	return `{"type":"assistant","sessionId":"` + session + `","timestamp":"` + ts + `","requestId":"` + req + `",` +
		`"message":{"id":"` + id + `","model":"` + model + `","usage":` + usageJSON + `,"content":[{"type":"text","text":"ok"}]}}`
}

func TestClaudeThinkingTokensAreReasoning(t *testing.T) {
	root := t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	write(t, filepath.Join(root, "projects", "p", "s1.jsonl"),
		claudeAssistant(ts, "s1", "m1", "r1", "claude-x",
			`{"input_tokens":3,"output_tokens":50,"output_tokens_details":{"thinking_tokens":40}}`),
		claudeAssistant(ts, "s1", "m2", "r2", "claude-x",
			`{"input_tokens":3,"output_tokens":10,"output_tokens_details":{"thinking_tokens":99}}`),
	)
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	CollectClaude(agg, []ClaudeDir{{root, "personal"}}, nil)
	rows := agg.Rows()
	if len(rows) != 1 || rows[0].Output != 60 || rows[0].Reasoning != 50 || rows[0].Total != 66 {
		t.Fatalf("rows = %+v, want output 60, reasoning 50 (capped at output), total 66", rows)
	}
}

func TestClaudeRepeatedMessageKeepsFinalUsage(t *testing.T) {
	root := t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	partial := `{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":100}`
	final := `{"input_tokens":5,"output_tokens":70,"cache_read_input_tokens":100}`
	write(t, filepath.Join(root, "projects", "p", "a.jsonl"),
		claudeAssistant(ts, "a", "m1", "r1", "claude-x", partial),
	)
	write(t, filepath.Join(root, "projects", "p", "b.jsonl"),
		claudeAssistant(ts, "b", "m1", "r1", "claude-x", final),
		claudeAssistant(ts, "b", "m1", "r1", "claude-x", partial),
	)
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	st := CollectClaude(agg, []ClaudeDir{{root, "personal"}}, nil)
	rows := agg.Rows()
	if st[0].Requests != 1 || len(rows) != 1 || rows[0].Requests != 1 || rows[0].Output != 70 || rows[0].Input != 105 {
		t.Fatalf("status %+v rows %+v, want one request with the final output 70", st, rows)
	}
	sessions := agg.SessionRows(false)
	if len(sessions) != 1 || sessions[0].ID != "a" {
		t.Fatalf("sessions = %+v, want the request kept on the session that logged it first", sessions)
	}
}

func TestClaudeRepeatedMessageKeepsFirstProfile(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	write(t, filepath.Join(first, "projects", "p", "a.jsonl"),
		claudeAssistant(ts, "a", "m1", "r1", "claude-x", `{"input_tokens":1,"output_tokens":1}`))
	write(t, filepath.Join(second, "projects", "p", "b.jsonl"),
		claudeAssistant(ts, "b", "m1", "r1", "claude-x", `{"input_tokens":1,"output_tokens":9}`))
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	st := CollectClaude(agg, []ClaudeDir{{first, "one"}, {second, "two"}}, nil)
	rows := agg.Rows()
	if len(rows) != 1 || rows[0].Profile != "one" || rows[0].Output != 9 {
		t.Fatalf("rows = %+v, want one row on profile one with output 9", rows)
	}
	if st[0].Requests != 1 || st[1].Requests != 0 {
		t.Fatalf("status = %+v, want the request counted once, on the first profile", st)
	}
}

func TestClaudeHaikuLongPromptsAreTagged(t *testing.T) {
	root := t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	write(t, filepath.Join(root, "projects", "p", "s1.jsonl"),
		claudeAssistant(ts, "s1", "m1", "r1", "claude-haiku-5-5",
			`{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":90000,"cache_creation_input_tokens":9990}`),
		claudeAssistant(ts, "s1", "m2", "r2", "claude-haiku-5-5",
			`{"input_tokens":11,"output_tokens":5,"cache_read_input_tokens":90000,"cache_creation_input_tokens":9990}`),
	)
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	CollectClaude(agg, []ClaudeDir{{root, "personal"}}, nil)
	by := map[string]int64{}
	for _, r := range agg.Rows() {
		by[r.Model] += r.Requests
	}
	if by["claude-haiku-5-5"] != 1 || by["claude-haiku-5-5"+pricing.LongSuffix] != 1 {
		t.Fatalf("models = %v, want one standard and one long-context request", by)
	}
}
