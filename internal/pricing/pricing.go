package pricing

import (
	"sort"
	"strings"

	"ai-usage/internal/usage"
)

const AsOf = "2026-12-17"

var Sources = []string{
	"https://platform.claude.com/docs/en/about-claude/pricing",
	"https://developers.openai.com/api/docs/pricing",
	"https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing",
	"https://docs.subq.ai",
	"https://ai.google.dev/gemini-api/docs/pricing",
	"https://docs.x.ai/docs/models",
}

const CopilotCreditUSD = 0.01

type Price struct {
	Input, CacheWrite, CacheWrite1h, CacheRead, Output float64
}

func anthropic(in, read, out float64) Price {
	return Price{Input: in, CacheWrite: in * 1.25, CacheWrite1h: in * 2, CacheRead: read, Output: out}
}

func openai(in, read, out float64) Price {
	return Price{Input: in, CacheWrite: in * 1.25, CacheWrite1h: in * 1.25, CacheRead: read, Output: out}
}

func subq(in, read, out float64) Price {
	return Price{Input: in, CacheRead: read, Output: out}
}

func gemini(in, read, out float64) Price {
	return Price{Input: in, CacheWrite: in, CacheWrite1h: in, CacheRead: read, Output: out}
}

func xai(in, read, out float64) Price {
	return Price{Input: in, CacheWrite: in, CacheWrite1h: in, CacheRead: read, Output: out}
}

var Table = map[string]Price{
	"claude-fable-5-2":  anthropic(8, 0.20, 40),
	"claude-mythos-5-2": anthropic(8, 0.20, 40),
	"claude-fable-5-1":  anthropic(10, 0.25, 50),
	"claude-mythos-5-1": anthropic(10, 0.25, 50),
	"claude-fable-5":    anthropic(10, 1, 50),
	"claude-mythos-5":   anthropic(10, 1, 50),
	"claude-opus-5-5":   anthropic(4, 0.20, 20),
	"claude-opus-5":     anthropic(5, 0.50, 25),
	"claude-opus-4-8":   anthropic(5, 0.50, 25),
	"claude-opus-4-7":   anthropic(5, 0.50, 25),
	"claude-opus-4-6":   anthropic(5, 0.50, 25),
	"claude-opus-4-5":   anthropic(5, 0.50, 25),
	"claude-opus-4-1":   anthropic(15, 1.50, 75),
	"claude-opus-4":     anthropic(15, 1.50, 75),
	"claude-sonnet-5-5": anthropic(2, 0.10, 10),
	"claude-sonnet-5":   anthropic(2, 0.20, 10),
	"claude-sonnet-4-6": anthropic(3, 0.30, 15),
	"claude-sonnet-4-5": anthropic(3, 0.30, 15),
	"claude-sonnet-4":   anthropic(3, 0.30, 15),
	"claude-haiku-5-5":  anthropic(0.10, 0.01, 0.50),
	"claude-haiku-4-5":  anthropic(1, 0.10, 5),

	"gpt-6.3-astra": openai(8, 0.40, 40),
	"gpt-6.2-astra": openai(8, 0.40, 40),
	"gpt-6-astra":   openai(10, 1, 50),
	"gpt-6.2-sol":   openai(2, 0.10, 10),
	"gpt-6.1-sol":   openai(2, 0.10, 10),
	"gpt-6-sol":     openai(2, 0.20, 10),
	"gpt-6.1-terra": openai(1, 0.05, 5),
	"gpt-6-luna":    openai(0.10, 0.01, 0.50),
	"gpt-5.6-sol":   openai(5, 0.50, 30),
	"gpt-5.6-terra": openai(2, 0.20, 12),
	"gpt-5.6-luna":  openai(0.20, 0.02, 1.20),

	"subq-savant-1.4":    subq(0.10, 0.01, 0.50),
	"subq-savant-latest": subq(0.10, 0.01, 0.50),
	"subq-snap-1.3":      subq(0.04, 0, 0),
	"subq-snap-latest":   subq(0.04, 0, 0),

	"gemini-4-carbon":              gemini(4, 0.20, 20),
	"gemini-4-argon":               gemini(4, 0.20, 20),
	"gemini-4-argon-trial":         gemini(4, 0.20, 20),
	"gemini-4-neon":                gemini(3, 0.15, 15),
	"gemini-pro-orchestrator-neon": gemini(3, 0.15, 15),
	"gemini-4-hydrogen":            gemini(1.50, 0.075, 7.50),
	"gemini-3.8-flash":             gemini(0.75, 0.075, 3.75),
	"gemini-3.1-pro-preview":       gemini(2, 0.20, 12),
	"gemini-3-pro-preview":         gemini(2, 0.20, 12),
	"gemini-3-flash-preview":       gemini(0.50, 0.05, 3),
	"gemini-3.1-flash-lite":        gemini(0.25, 0.025, 1.50),
	"gemini-2.5-pro":               gemini(1.25, 0.125, 10),
	"gemini-2.5-flash":             gemini(0.30, 0.03, 2.50),
	"gemini-2.5-flash-lite":        gemini(0.10, 0.01, 0.40),
	"mai-code-1.1-flash":           openai(0.20, 0.02, 1.20),
	"gpt-5":                        openai(1.25, 0.125, 10),
	"gpt-5-mini":                   openai(0.25, 0.025, 2),
	"grok-4.7":                     xai(2, 0.50, 6),
	"grok-4.6":                     xai(2, 0.50, 6),
	"grok-4.5":                     xai(2, 0.30, 6),
	"grok-code":                    xai(1, 0.20, 2),
	"grok-code-fast-1":             xai(1, 0.20, 2),
	"flint-40b-free":               {},
}

const LongSuffix = "[long]"

type longTier struct {
	threshold int64
	price     Price
}

const openAILongThreshold = 272_000

var longTiers = func() map[string]longTier {
	tiers := map[string]longTier{
		"claude-haiku-5-5": {100_000, anthropic(0.50, 0.05, 2.50)},
	}
	for m, p := range Table {
		if strings.HasPrefix(m, "gpt-") {
			tiers[m] = longTier{openAILongThreshold, openai(p.Input*2, p.CacheRead*2, p.Output*1.5)}
		}
	}
	return tiers
}()

func LongContext(model string, prompt int64) string {
	if key, ok := tableKey(model); ok {
		if t, ok := longTiers[key]; ok && prompt > t.threshold {
			return model + LongSuffix
		}
	}
	return model
}

func Lookup(model string) (Price, bool) {
	base, long := strings.CutSuffix(strings.ToLower(strings.TrimSpace(model)), LongSuffix)
	key, ok := tableKey(base)
	if !ok {
		return Price{}, false
	}
	if t, ok := longTiers[key]; ok && long {
		return t.price, true
	}
	return Table[key], true
}

func tableKey(model string) (string, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.IndexByte(m, '['); i >= 0 {
		m = m[:i]
	}
	if i := strings.LastIndexAny(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimPrefix(m, "anthropic.")
	if _, ok := Table[m]; ok {
		return m, true
	}
	if strings.HasPrefix(m, "claude-") {
		m = strings.ReplaceAll(m, ".", "-")
		m = strings.TrimSuffix(m, "-thinking")
	}
	if i := strings.LastIndexByte(m, '-'); i > 0 && len(m)-i-1 == 8 && isDigits(m[i+1:]) {
		m = m[:i]
	}
	_, ok := Table[m]
	return m, ok
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

func (p Price) Cost(x usage.Metrics) float64 {
	w1h := min(x.CacheWrite1h, x.CacheWrite)
	fresh := max(x.Input-x.Cached-x.CacheWrite, 0)
	usd := float64(fresh)*p.Input + float64(x.Cached)*p.CacheRead +
		float64(x.CacheWrite-w1h)*p.CacheWrite + float64(w1h)*p.CacheWrite1h + float64(x.Output)*p.Output
	return usd / 1e6
}

type Estimate struct {
	USD      float64
	Priced   int64
	Unpriced map[string]int64
}

func (e *Estimate) Add(model string, x usage.Metrics) {
	if p, ok := Lookup(model); ok {
		e.USD += p.Cost(x)
		e.Priced += x.Total
		return
	}
	if x.Total == 0 {
		return
	}
	if e.Unpriced == nil {
		e.Unpriced = map[string]int64{}
	}
	e.Unpriced[model] += x.Total
}

func (e *Estimate) AddCredits(credits float64, x usage.Metrics) {
	e.USD += credits * CopilotCreditUSD
	e.Priced += x.Total
}

func (e *Estimate) Merge(o Estimate) {
	e.USD += o.USD
	e.Priced += o.Priced
	for k, v := range o.Unpriced {
		if e.Unpriced == nil {
			e.Unpriced = map[string]int64{}
		}
		e.Unpriced[k] += v
	}
}

func (e Estimate) UnpricedModels() []string {
	out := make([]string, 0, len(e.Unpriced))
	for k := range e.Unpriced {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if e.Unpriced[out[i]] != e.Unpriced[out[j]] {
			return e.Unpriced[out[i]] > e.Unpriced[out[j]]
		}
		return out[i] < out[j]
	})
	return out
}

func (e Estimate) UnpricedTokens() int64 {
	var n int64
	for _, v := range e.Unpriced {
		n += v
	}
	return n
}
