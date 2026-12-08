package view

import (
	"testing"
	"time"

	"ai-usage/internal/history"
	"ai-usage/internal/snapshot"
	"ai-usage/internal/usage"
)

func TestPiProvidersAreDistinctGroups(t *testing.T) {
	now := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC)
	snap := &snapshot.Snapshot{
		Meta: snapshot.Meta{Generated: now, Since: now.Add(-24 * time.Hour), TZ: "UTC", Days: 1},
		Rows: []history.HourRow{
			{
				T:       now.Add(-time.Hour),
				Tool:    usage.ToolPi,
				Profile: "subq",
				Model:   "subq-savant-1.4",
				Metrics: usage.Metrics{Requests: 2, Input: 2000, Cached: 500, Output: 400, Total: 2400},
			},
			{
				T:       now.Add(-time.Hour),
				Tool:    usage.ToolPi,
				Profile: "fleet-local",
				Model:   "qwen3-coder-30b",
				Metrics: usage.Metrics{Requests: 1, Input: 1000, Output: 200, Total: 1200},
			},
		},
	}

	d := Build(snap, Filters{Tab: "pi", Range: "24h", Metric: "total"}, now)
	if len(d.Stack.Series) != 2 {
		t.Fatalf("stack series = %d, want 2: %+v", len(d.Stack.Series), d.Stack.Series)
	}
	if len(d.Cards) != 2 {
		t.Fatalf("cards = %d, want 2: %+v", len(d.Cards), d.Cards)
	}
	if d.Cards[0].Group.Key != "pi:fleet-local" || d.Cards[0].Group.Label != "Pi · fleet-local" {
		t.Fatalf("card[0] = %+v", d.Cards[0].Group)
	}
	if d.Cards[1].Group.Key != "pi:subq" || d.Cards[1].Group.Label != "Pi · subq" {
		t.Fatalf("card[1] = %+v", d.Cards[1].Group)
	}
	if len(d.Mix) != 2 {
		t.Fatalf("mix = %d, want 2", len(d.Mix))
	}
	if d.TabCounts["pi"] != 2 {
		t.Fatalf("tab count pi = %d, want 2", d.TabCounts["pi"])
	}
	if len(d.APICost.Rows) != 1 || d.APICost.Rows[0].Group.Key != "pi:subq" {
		t.Fatalf("api cost rows = %+v, want only pi:subq", d.APICost.Rows)
	}
	if len(d.APICost.Unpriced) != 1 || d.APICost.Unpriced[0] != "qwen3-coder-30b" {
		t.Fatalf("unpriced = %v, want [qwen3-coder-30b]", d.APICost.Unpriced)
	}

	subqOnly := Build(snap, Filters{Tab: "pi", Profile: "pi:subq", Range: "24h", Metric: "total"}, now)
	if len(subqOnly.Cards) != 1 || subqOnly.Cards[0].Group.Key != "pi:subq" {
		t.Fatalf("filtered cards = %+v, want only pi:subq", subqOnly.Cards)
	}
}
