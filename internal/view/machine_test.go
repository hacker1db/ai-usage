package view_test

import (
	"net/url"
	"testing"
	"time"

	"ai-usage/internal/history"
	"ai-usage/internal/snapshot"
	"ai-usage/internal/usage"
	"ai-usage/internal/view"
)

func machineFixture(now time.Time) *snapshot.Snapshot {
	var rows []history.HourRow
	for _, m := range []struct {
		name  string
		total int64
	}{{"work", 100}, {"mini", 7}} {
		r := history.FromUsage(usage.Row{Key: usage.Key{Bucket: now.Add(-time.Hour).Format("2006-01-02T15") + ":00",
			Tool: "codex", Profile: "personal-chatgpt", Model: "m"}, Metrics: usage.Metrics{Requests: 1, Total: m.total}})
		r.Machine = m.name
		rows = append(rows, r)
	}
	return &snapshot.Snapshot{Meta: snapshot.Meta{Generated: now, Since: now.AddDate(0, 0, -7), Days: 35, Machine: "work"},
		Columns: history.Columns, Rows: rows,
		Sessions: []usage.SessionRow{{Tool: "codex", Profile: "personal-chatgpt", ID: "s", First: now.Format(time.RFC3339), Last: now.Format(time.RFC3339)}}}
}

func TestMachineFilterNarrowsRowsAndHidesLocalSessions(t *testing.T) {
	now := time.Now()
	s := machineFixture(now)
	all := view.Build(s, view.Defaults, now)
	if len(all.Machines) != 3 || all.Machine.Value != 107 || all.Machines[1].ID != "work" || !all.Machines[1].Local {
		t.Fatalf("machines %+v", all.Machines)
	}
	f := view.FromQuery(url.Values{"machine": {"mini"}})
	mini := view.Build(s, f, now)
	if mini.Filters.Machine != "mini" || mini.Profiles[0].Value != 7 {
		t.Fatalf("filtered %+v value %v", mini.Filters, mini.Profiles[0].Value)
	}
	if s.Rows[0].Machine != "work" || len(s.Rows) != 2 {
		t.Fatal("filter mutated the snapshot")
	}
	if got := f.Link("range", "30d"); got != "?machine=mini&range=30d" {
		t.Fatalf("link %q", got)
	}
}

func TestSingleMachineShowsNoMachineBar(t *testing.T) {
	now := time.Now()
	s := machineFixture(now)
	s.Rows = s.Rows[:1]
	if d := view.Build(s, view.FromQuery(url.Values{"machine": {"mini"}}), now); len(d.Machines) != 0 || d.Filters.Machine != "" {
		t.Fatalf("%+v", d.Machines)
	}
}
