package view

import (
	"testing"
	"time"

	"ai-usage/internal/history"
	"ai-usage/internal/snapshot"
	"ai-usage/internal/usage"
)

func TestOpenCodeProvidersAreDistinctGroups(t *testing.T) {
	now := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC)
	snap := &snapshot.Snapshot{
		Meta: snapshot.Meta{Generated: now, Since: now.Add(-24 * time.Hour), TZ: "UTC", Days: 1},
		Rows: []history.HourRow{
			{
				T:       now.Add(-time.Hour),
				Tool:    usage.ToolOpenCode,
				Profile: "anthropic",
				Model:   "claude-haiku-4-5",
				Metrics: usage.Metrics{Requests: 2, Input: 2000, Cached: 1000, Output: 400, Total: 2400},
			},
			{
				T:       now.Add(-time.Hour),
				Tool:    usage.ToolOpenCode,
				Profile: "github-copilot",
				Model:   "claude-sonnet-4.5",
				Metrics: usage.Metrics{Requests: 1, Input: 1000, Cached: 500, Output: 200, Total: 1200},
			},
		},
	}

	d := Build(snap, Filters{Tab: "opencode", Range: "24h", Metric: "total"}, now)
	if len(d.Stack.Series) != 2 || len(d.Cards) != 2 {
		t.Fatalf("series=%d cards=%d, want 2 each", len(d.Stack.Series), len(d.Cards))
	}
	if d.Cards[0].Group.Key != "opencode:anthropic" || d.Cards[0].Group.Label != "OpenCode · anthropic" {
		t.Fatalf("card[0] = %+v", d.Cards[0].Group)
	}
	if d.Cards[1].Group.Key != "opencode:github-copilot" || d.Cards[1].Group.Label != "OpenCode · github-copilot" {
		t.Fatalf("card[1] = %+v", d.Cards[1].Group)
	}
	if d.TabCounts["opencode"] != 2 {
		t.Fatalf("tab count opencode = %d, want 2", d.TabCounts["opencode"])
	}
	if len(d.APICost.Rows) != 2 || len(d.APICost.Unpriced) != 0 {
		t.Fatalf("api cost rows=%+v unpriced=%v", d.APICost.Rows, d.APICost.Unpriced)
	}
}
