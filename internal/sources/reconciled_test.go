package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-usage/internal/usage"
)

const reconcileFixture = `{"generated":"2026-12-18T06:00:00Z","window_start":"2026-11-18","window_end":"2026-12-17","results":[
 {"source":"github-copilot","login":"ok","metrics":[{"metric":"cost_usd","truth":0,"collected":0}]},
 {"source":"gemini-api","login":"ok","message":"uncounted","metrics":[
   {"metric":"input_tokens","model":"gemini-x","truth":2648,"collected":0},
   {"metric":"output_tokens","model":"gemini-x","truth":893,"collected":0}],
  "gaps":[{"date":"2026-11-28","model":"gemini-x","input_tokens":2648,"output_tokens":893}]},
 {"source":"azure-foundry","login":"expired","message":"the Azure CLI sign-in expired","fix":"az login"},
 {"source":"subq","login":"unreachable","message":"no usage API"}]}`

func TestCollectReconcileAddsGapsAndStatuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "latest.json")
	if err := os.WriteFile(path, []byte(reconcileFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	agg := usage.NewAggregator(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), usage.Daily)
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	st := CollectReconcile(agg, path, now)
	if len(st) != 5 || st[0].Status != "ok" || st[0].Requests != 1 {
		t.Fatalf("%+v", st)
	}
	want := []string{"match:", "drift: gemini-x input_tokens: local 0 vs provider 2648", "blocked: expired sign-in", "unreachable:"}
	for i, prefix := range want {
		if !strings.HasPrefix(st[i+1].Status, prefix) {
			t.Errorf("status %d = %q, want prefix %q", i+1, st[i+1].Status, prefix)
		}
	}
	if !strings.Contains(st[3].Status, "fix: az login") {
		t.Errorf("blocked status hides the fix: %q", st[3].Status)
	}
	var in, out int64
	for _, r := range agg.Rows() {
		if r.Tool != ToolProviderGap || r.Profile != "gemini-api" || r.Model != "gemini-x" {
			t.Fatalf("row %+v", r)
		}
		in += r.Input
		out += r.Output
	}
	if in != 2648 || out != 893 {
		t.Fatalf("gap tokens %d/%d", in, out)
	}

	later := CollectReconcile(usage.NewAggregator(time.Time{}, usage.Daily), path, now.AddDate(0, 0, 10))
	if !strings.Contains(later[1].Status, "run ai-usage reconcile") {
		t.Fatalf("old snapshot not flagged: %q", later[1].Status)
	}
	missing := CollectReconcile(usage.NewAggregator(time.Time{}, usage.Daily), filepath.Join(t.TempDir(), "none.json"), now)
	if len(missing) != 1 || !strings.HasPrefix(missing[0].Status, "not found") {
		t.Fatalf("%+v", missing)
	}
}
