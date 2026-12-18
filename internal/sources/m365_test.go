package sources

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-usage/internal/m365"
	"ai-usage/internal/usage"
)

func TestCollectM365(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m365.json")
	today := time.Now().Format("2006-01-02")
	old := time.Now().AddDate(0, 0, -60).Format("2006-01-02")
	s, _ := m365.Load(path)
	s.Merge("me@x", []m365.Day{
		{Date: today, Actions: 4, Word: true, Outlook: true},
		{Date: old, Actions: 7},
	})
	s.Synced = time.Now().UTC()
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	agg := usage.NewAggregator(time.Now().AddDate(0, 0, -7), usage.Daily)
	st := CollectM365(agg, path)
	if st.Status != "ok" || st.Requests != 4 {
		t.Fatalf("status %+v", st)
	}
	var reqs, total int64
	for _, r := range agg.Rows() {
		if r.Tool != usage.ToolM365 || r.Profile != M365Profile {
			t.Fatalf("row %+v", r)
		}
		reqs += r.Requests
		total += r.Total
	}
	if reqs != 4 || total != 0 {
		t.Fatalf("requests %d total %d", reqs, total)
	}
	if st := CollectM365(usage.NewAggregator(time.Now(), usage.Daily), filepath.Join(t.TempDir(), "none")); st.Status != "not found" {
		t.Fatalf("missing store: %+v", st)
	}
}

func TestCollectM365ReportsStaleStore(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	fresh := m365.Store{Days: map[string]m365.Day{}, Synced: now.Add(-time.Hour)}
	if got := m365Freshness(fresh, now); got != "ok" {
		t.Fatalf("fresh store: %q", got)
	}
	old := m365.Store{Days: map[string]m365.Day{"2026-12-01": {Date: "2026-12-01", FetchedAtUTC: "2026-12-02T08:00:00Z"}}}
	if got := m365Freshness(old, now); !strings.HasPrefix(got, "stale: last synced 2026-12-0") {
		t.Fatalf("old store: %q", got)
	}
	failed := m365.Store{Synced: now.Add(-time.Hour), LastError: "graph 403: Forbidden"}
	if got := m365Freshness(failed, now); !strings.HasPrefix(got, "stale: last m365-sync failed (graph 403") {
		t.Fatalf("failed sync: %q", got)
	}

	path := filepath.Join(t.TempDir(), "m365.json")
	if err := failed.Save(path); err != nil {
		t.Fatal(err)
	}
	st := CollectM365(usage.NewAggregator(time.Time{}, usage.Daily), path)
	if !strings.HasPrefix(st.Status, "stale: ") {
		t.Fatalf("collector hid the failed sync: %+v", st)
	}
}
