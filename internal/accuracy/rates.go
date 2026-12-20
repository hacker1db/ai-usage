package accuracy

import (
	"regexp"
	"strings"

	"ai-usage/internal/pricing"
	"ai-usage/internal/usage"
)

type rates struct{ input, read, write, longWrite, output float64 }

var snapshot = map[string]rates{
	"claude-fable-5-2":   {8, .2, 10, 16, 40},
	"claude-mythos-5-2":  {8, .2, 10, 16, 40},
	"claude-fable-5-1":   {10, .25, 12.5, 20, 50},
	"claude-mythos-5-1":  {10, .25, 12.5, 20, 50},
	"claude-fable-5":     {10, 1, 12.5, 20, 50},
	"claude-mythos-5":    {10, 1, 12.5, 20, 50},
	"claude-opus-5-5":    {4, .2, 5, 8, 20},
	"claude-opus-5":      {5, .5, 6.25, 10, 25},
	"claude-opus-4-8":    {5, .5, 6.25, 10, 25},
	"claude-opus-4-7":    {5, .5, 6.25, 10, 25},
	"claude-opus-4-6":    {5, .5, 6.25, 10, 25},
	"claude-opus-4-5":    {5, .5, 6.25, 10, 25},
	"claude-sonnet-5-5":  {2, .1, 2.5, 4, 10},
	"claude-sonnet-5":    {2, .2, 2.5, 4, 10},
	"claude-sonnet-4-6":  {3, .3, 3.75, 6, 15},
	"claude-sonnet-4-5":  {3, .3, 3.75, 6, 15},
	"claude-haiku-5-5":   {.1, .01, .125, .2, .5},
	"claude-haiku-4-5":   {1, .1, 1.25, 2, 5},
	"gpt-6.3-astra":      {8, .4, 10, 20, 40},
	"gpt-6.2-astra":      {8, .4, 10, 20, 40},
	"gpt-6-astra":        {10, 1, 12.5, 0, 50},
	"gpt-6.2-sol":        {2, .1, 2.5, 5, 10},
	"gpt-6.1-sol":        {2, .1, 2.5, 0, 10},
	"gpt-6.1-terra":      {1, .05, 1.25, 2.5, 5},
	"gpt-6-luna":         {.1, .01, .125, .25, .5},
	"gpt-5.6-luna":       {.2, .02, 0, 0, 1.2},
	"gemini-4-carbon":    {4, .2, 0, 0, 20},
	"gemini-4-neon":      {3, .15, 0, 0, 15},
	"gemini-4-hydrogen":  {1.5, .075, 0, 0, 7.5},
	"gemini-3.8-flash":   {.75, .075, 0, 0, 3.75},
	"subq-savant-1.4":    {.1, .01, 0, 0, .5},
	"subq-savant-latest": {.1, .01, 0, 0, .5},
}

var suffix = regexp.MustCompile(`(-[0-9]{8}|-[0-9]{4}-[0-9]{2}-[0-9]{2})$`)

func reference(e event) (float64, []string, bool) {
	if e.credits != nil {
		return *e.credits / 100, nil, true
	}
	name, _, _ := strings.Cut(strings.ToLower(e.model), "[")
	name = strings.TrimPrefix(name[strings.LastIndex(name, "/")+1:], "anthropic.")
	name = suffix.ReplaceAllString(name, "")
	if strings.HasPrefix(name, "claude-") {
		name = strings.ReplaceAll(name, ".", "-")
	}
	r, ok := snapshot[name]
	if !ok || e.CacheWrite > 0 && r.write == 0 {
		return 0, []string{"unknown_reference"}, false
	}
	var flags []string
	p, priced := pricing.Lookup(e.model)
	if !priced {
		flags = append(flags, "missing_price")
	} else {
		if e.Cached > 0 && p.CacheRead != r.read {
			flags = append(flags, "cache_read_rate")
		}
		if e.CacheWrite > e.CacheWrite1h && p.CacheWrite != r.write || e.CacheWrite1h > 0 && p.CacheWrite1h != r.longWrite {
			flags = append(flags, "cache_write_rate")
		}
		if p.Input != r.input || p.Output != r.output {
			flags = append(flags, "base_rate")
		}
	}
	if strings.HasPrefix(name, "gpt-") && e.Input > 272000 {
		flags = append(flags, "long_context")
		r.input *= 2
		r.read *= 2
		r.write *= 2
		r.longWrite *= 2
		r.output *= 1.5
	}
	if name == "claude-haiku-5-5" && e.Input > 100000 {
		flags = append(flags, "long_context")
		r = rates{.5, .05, .625, 1, 2.5}
	}
	scale := 1.
	switch e.tier {
	case "", "standard", "default", "auto":
	case "priority", "fast":
		flags = append(flags, "fast")
		scale = 2
		if strings.HasPrefix(name, "gemini-4-") {
			scale = 1.8
		}
	default:
		return 0, append(flags, "unknown_tier"), false
	}
	usd := float64(max(0, e.Input-e.Cached-e.CacheWrite))*r.input + float64(e.Cached)*r.read +
		float64(e.CacheWrite-e.CacheWrite1h)*r.write + float64(e.CacheWrite1h)*r.longWrite + float64(e.Output)*r.output
	return scale * usd / 1e6, flags, true
}

func estimate(r usage.Row) float64 {
	var e pricing.Estimate
	if r.Tool == usage.ToolCopilot && r.CopilotAIU > 0 {
		e.AddCredits(r.CopilotAIU, r.Metrics)
	} else {
		e.Add(r.Model, r.Metrics)
	}
	return e.USD
}
