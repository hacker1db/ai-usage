package snapshot

import (
	"strconv"
	"testing"
	"time"

	"ai-usage/internal/history"
	"ai-usage/internal/usage"
)

func tagged(t *testing.T, change func(*Snapshot)) string {
	t.Helper()
	s := &Snapshot{
		Meta: Meta{Generated: time.Date(2026, 12, 26, 9, 10, 0, 0, time.Local), CollectMS: 40, CacheHits: 3},
		Rows: []history.HourRow{{Hour: "2026-12-26T09:00", Tool: "codex", Metrics: usage.Metrics{Total: 5}}},
	}
	if change != nil {
		change(s)
	}
	tag, err := contentTag(s)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func TestContentTagIgnoresCollectionTiming(t *testing.T) {
	base := tagged(t, nil)
	same := tagged(t, func(s *Snapshot) {
		s.Meta.Generated = s.Meta.Generated.Add(30 * time.Second)
		s.Meta.CollectMS, s.Meta.CacheHits, s.Meta.CacheMisses = 90, 1, 2
	})
	if same != base {
		t.Errorf("timing alone changed the tag: %s and %s", base, same)
	}
	for name, change := range map[string]func(*Snapshot){
		"usage": func(s *Snapshot) { s.Rows[0].Total++ },
		"hour":  func(s *Snapshot) { s.Meta.Generated = s.Meta.Generated.Add(time.Hour) },
		"error": func(s *Snapshot) { s.Meta.ConfigError = "broken" },
	} {
		if tagged(t, change) == base {
			t.Errorf("%s change kept the tag", name)
		}
	}
}

func TestWithGeneratedLeavesTheOriginalAlone(t *testing.T) {
	before := time.Date(2026, 12, 26, 9, 10, 0, 0, time.UTC)
	after := before.Add(30 * time.Second)
	s := &Snapshot{Meta: Meta{Generated: before}}
	updated := s.WithGenerated(strconv.FormatInt(after.UnixMilli(), 10))
	if !updated.Meta.Generated.Equal(after) || !s.Meta.Generated.Equal(before) {
		t.Errorf("updated %v, original %v", updated.Meta.Generated, s.Meta.Generated)
	}
	if s.WithGenerated("") != s {
		t.Error("a missing header must keep the snapshot")
	}
}
