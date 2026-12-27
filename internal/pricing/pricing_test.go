package pricing

import (
	"math"
	"testing"

	"ai-usage/internal/usage"
)

func TestLookupVariants(t *testing.T) {
	for _, m := range []string{"claude-opus-5-5", "claude-fable-5[1m]", "anthropic.claude-opus-4-8", "claude-opus-4.8",
		"claude-opus-4-6-thinking", "claude-sonnet-4-5-20250929", "openai/gpt-6.1-sol", "GPT-6-LUNA",
		"subq-savant-1.4", "subq/subq-savant-1.4", "subq-savant-latest", "subq-snap-1.3", "subq-snap-latest",
		"gemini-4-neon", "gemini-4-carbon", "gemini-4-argon", "gemini-4-argon-trial", "gemini-4-hydrogen",
		"gemini-3.8-flash", "gemini-pro-orchestrator-neon", "mai-code-1.1-flash", "gpt-5", "gpt-5-mini",
		"grok-4.7", "grok-code", "flint-40b-free"} {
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

func TestSubQCost(t *testing.T) {
	p, ok := Lookup("subq-savant-1.4")
	if !ok {
		t.Fatal("subq-savant-1.4 not found")
	}
	x := usage.Metrics{Input: 3_000_000, Cached: 1_000_000, Output: 1_000_000, Total: 4_000_000}
	if got, want := p.Cost(x), 0.20+0.01+0.50; math.Abs(got-want) > 1e-9 {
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

func TestGeminiAndClaudeThinkingCost(t *testing.T) {
	p, ok := Lookup("gemini-4-neon")
	if !ok {
		t.Fatal("gemini-4-neon not found")
	}
	x := usage.Metrics{Input: 2_000_000, Cached: 1_000_000, Output: 1_000_000, Total: 3_000_000}
	if got, want := p.Cost(x), 3.00+0.15+15.00; math.Abs(got-want) > 1e-9 {
		t.Fatalf("gemini-4-neon cost = %v, want %v", got, want)
	}
	cp, ok := Lookup("claude-opus-4-6-thinking")
	if !ok {
		t.Fatal("claude-opus-4-6-thinking not found")
	}
	if got, want := cp.Cost(x), 5.00+0.50+25.00; math.Abs(got-want) > 1e-9 {
		t.Fatalf("claude-opus-4-6-thinking cost = %v, want %v", got, want)
	}
}

func TestCodexModelsArePriced(t *testing.T) {
	want := map[string]Price{
		"gpt-6.3-astra": openai(8, 0.40, 40),
		"gpt-6.2-astra": openai(8, 0.40, 40),
		"gpt-6.2-sol":   openai(2, 0.10, 10),
		"gpt-5.6-sol":   openai(5, 0.50, 30),
		"gpt-5.6-terra": openai(2, 0.20, 12),
		"gpt-5.6-luna":  openai(0.20, 0.02, 1.20),
	}
	for m, w := range want {
		if p, ok := Lookup(m); !ok || p != w {
			t.Errorf("Lookup(%q) = %+v, %v; want %+v", m, p, ok, w)
		}
	}
}

func TestLongContextTierIsPerRequest(t *testing.T) {
	cases := []struct {
		model  string
		prompt int64
		want   string
	}{
		{"claude-haiku-5-5", 100_000, "claude-haiku-5-5"},
		{"claude-haiku-5-5", 100_001, "claude-haiku-5-5" + LongSuffix},
		{"claude-opus-5-5", 900_000, "claude-opus-5-5"},
		{"gpt-6.2-sol", 272_000, "gpt-6.2-sol"},
		{"gpt-6.2-sol", 272_001, "gpt-6.2-sol" + LongSuffix},
		{"codex-auto-review", 900_000, "codex-auto-review"},
		{"", 900_000, ""},
	}
	for _, c := range cases {
		if got := LongContext(c.model, c.prompt); got != c.want {
			t.Errorf("LongContext(%q, %d) = %q, want %q", c.model, c.prompt, got, c.want)
		}
	}
}

func TestLongContextPrices(t *testing.T) {
	x := usage.Metrics{Input: 4_000_000, Cached: 1_000_000, CacheWrite: 2_000_000, CacheWrite1h: 1_000_000,
		Output: 1_000_000, Total: 5_000_000}
	haiku, ok := Lookup("claude-haiku-5-5" + LongSuffix)
	if !ok {
		t.Fatal("long-context haiku not priced")
	}
	if got, want := haiku.Cost(x), 0.50+0.05+0.625+1+2.50; math.Abs(got-want) > 1e-9 {
		t.Fatalf("long haiku cost = %v, want %v", got, want)
	}
	sol, ok := Lookup("openai/gpt-6.2-sol" + LongSuffix)
	if !ok {
		t.Fatal("long-context gpt-6.2-sol not priced")
	}
	y := usage.Metrics{Input: 3_000_000, Cached: 1_000_000, Output: 1_000_000, Total: 4_000_000}
	if got, want := sol.Cost(y), 2*4+0.20+15.0; math.Abs(got-want) > 1e-9 {
		t.Fatalf("long gpt-6.2-sol cost = %v, want %v", got, want)
	}
	if p, ok := Lookup("claude-opus-5-5" + LongSuffix); !ok || p != anthropic(4, 0.20, 20) {
		t.Fatalf("a model without a long tier should keep its standard price, got %+v %v", p, ok)
	}
}
