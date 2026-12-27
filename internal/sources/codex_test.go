package sources

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"ai-usage/internal/pricing"
	"ai-usage/internal/usage"
)

func codexUsageLine(ts, rid, model string, in, cached, out int) string {
	return `{"type":"token_usage_record","timestamp":"` + ts + `","payload":{"response_id":"` + rid + `","model":"` + model + `",` +
		`"usage":{"input_tokens":` + strconv.Itoa(in) + `,"cached_input_tokens":` + strconv.Itoa(cached) + `,"output_tokens":` + strconv.Itoa(out) + `}}}`
}

func codexGuardian(ts, rid, model string, in, cached, out int) string {
	return `{"type":"event_msg","timestamp":"` + ts + `","payload":{"type":"raw_response_completed","response_id":"` + rid + `",` +
		`"guardian":{"model":"` + model + `"},"token_usage":{"input_tokens":` + strconv.Itoa(in) + `,"cached_input_tokens":` + strconv.Itoa(cached) +
		`,"output_tokens":` + strconv.Itoa(out) + `}}}`
}

func TestCodexGuardianResponsesWithoutRecordsAreCounted(t *testing.T) {
	root := t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	meta := `{"type":"session_meta","timestamp":"` + ts + `","payload":{"id":"main","model_provider":"openai"}}`
	write(t, filepath.Join(root, "sessions", "2026", "a.jsonl"),
		meta,
		`{"type":"turn_context","timestamp":"`+ts+`","payload":{"model":"gpt-x"}}`,
		codexUsageLine(ts, "resp-1", "gpt-x", 100, 40, 10),
		codexGuardian(ts, "resp-g1", "reviewer-x", 200, 50, 5),
		codexGuardian(ts, "resp-g2", "reviewer-x", 300, 60, 7),
	)
	write(t, filepath.Join(root, "sessions", "2026", "z.jsonl"),
		`{"type":"session_meta","timestamp":"`+ts+`","payload":{"id":"review","model_provider":"openai"}}`,
		codexUsageLine(ts, "resp-g2", "reviewer-x", 300, 60, 7),
	)
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	st := CollectCodex(agg, root, nil)
	by := map[string]usage.Row{}
	for _, r := range agg.Rows() {
		by[r.Model] = r
	}
	g := by["reviewer-x"]
	if st.Requests != 3 || g.Requests != 2 || g.Input != 500 || g.Cached != 110 || g.Output != 12 {
		t.Fatalf("status %+v rows %+v, want 3 requests and reviewer-x counted once per response", st, agg.Rows())
	}
}

func TestCodexLongInputRequestsAreTagged(t *testing.T) {
	root := t.TempDir()
	ts := time.Now().UTC().Format(time.RFC3339)
	write(t, filepath.Join(root, "sessions", "2026", "a.jsonl"),
		`{"type":"session_meta","timestamp":"`+ts+`","payload":{"id":"main","model_provider":"openai"}}`,
		codexUsageLine(ts, "resp-1", "gpt-6.2-sol", 272000, 200000, 10),
		codexUsageLine(ts, "resp-2", "gpt-6.2-sol", 272001, 200000, 10),
	)
	agg := usage.NewAggregator(time.Now().Add(-time.Hour), usage.Daily)
	CollectCodex(agg, root, nil)
	by := map[string]int64{}
	for _, r := range agg.Rows() {
		by[r.Model] += r.Requests
	}
	if by["gpt-6.2-sol"] != 1 || by["gpt-6.2-sol"+pricing.LongSuffix] != 1 {
		t.Fatalf("models = %v, want one standard and one long-context request", by)
	}
}
