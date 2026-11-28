package pricing

import (
	"math"
	"testing"
	"time"

	"ai-usage/internal/usage"
)

func TestLookupVariants(t *testing.T) {
	for _, m := range []string{"claude-opus-5-5", "claude-fable-5[1m]", "anthropic.claude-opus-4-8", "claude-opus-4.8",
		"claude-sonnet-4-5-20250929", "openai/gpt-6.1-sol", "GPT-6-LUNA"} {
		if _, ok := Lookup(m); !ok {
			t.Errorf("Lookup(%q) not found", m)
		}
	}
	for _, m := range []string{"opus", "<synthetic>", "codex-auto-review", ""} {
		if _, ok := Lookup(m); ok {
			t.Errorf("Lookup(%q) found an ambiguous or unknown model", m)
		}
	}
}

func TestCostSplitsInputByCacheKind(t *testing.T) {
	p, _ := Lookup("claude-opus-5-5")
	x := usage.Metrics{Input: 4_000_000, Cached: 1_000_000, CacheWrite: 2_000_000, CacheWrite1h: 1_000_000,
		Output: 1_000_000, Total: 5_000_000}

	if got, want := p.Cost(x), 4+0.20+5+8+20.0; math.Abs(got-want) > 1e-9 {
		t.Fatalf("cost = %v, want %v", got, want)
	}
}

func TestEstimateTracksUnpriced(t *testing.T) {
	var e Estimate
	e.Add("gpt-6.1-sol", usage.Metrics{Input: 1_000_000, Total: 1_000_000})
	e.Add("opus", usage.Metrics{Input: 10, Total: 10})
	e.Add("codex-auto-review", usage.Metrics{Input: 50, Total: 50})
	if math.Abs(e.USD-2) > 1e-9 || e.Priced != 1_000_000 || e.UnpricedTokens() != 60 {
		t.Fatalf("estimate = %+v", e)
	}
	if got := e.UnpricedModels(); got[0] != "codex-auto-review" {
		t.Fatalf("unpriced = %v", got)
	}
}

func TestGeminiGatewayModelsArePriced(t *testing.T) {
	p, ok := LookupAt("models/gemini-4-argon", time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC))
	if !ok || p.Input != 2 || p.CacheRead != 0.10 || p.Output != 10 || p.CacheWrite != p.Input {
		t.Fatalf("%+v %v", p, ok)
	}
}

func TestScheduledGeminiRatesFollowUsageTime(t *testing.T) {
	before, _ := LookupAt("gemini-4-argon", time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC))
	after, _ := LookupAt("gemini-4-argon", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if before.Input != 2 || after.Input != 4 || after.Output != 20 || after.CacheRead != 0.20 {
		t.Fatalf("before %+v after %+v", before, after)
	}
	var e Estimate
	e.AddAt("gemini-4-argon", time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC), usage.Metrics{Input: 1e6, Total: 1e6})
	e.AddAt("gemini-4-argon", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC), usage.Metrics{Input: 1e6, Total: 1e6})
	if e.USD != 6 {
		t.Fatalf("usd %v", e.USD)
	}
}
