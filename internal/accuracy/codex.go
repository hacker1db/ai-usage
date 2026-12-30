package accuracy

import (
	"fmt"
	"time"

	"ai-usage/internal/usage"
)

type counters struct {
	In    int64 `json:"input_tokens"`
	Read  int64 `json:"cached_input_tokens"`
	Write int64 `json:"cache_write_input_tokens"`
	Out   int64 `json:"output_tokens"`
	Think int64 `json:"reasoning_output_tokens"`
}

type rolloutLine struct {
	Type      string
	Timestamp time.Time
	Payload   struct {
		Type, ID, Model string
		Response        string `json:"response_id"`
		Provider        string `json:"model_provider"`
		ProviderID      string `json:"model_provider_id"`
		Tier            string `json:"service_tier"`
		Settings        struct {
			Model    string
			Provider string `json:"model_provider_id"`
			Tier     string `json:"service_tier"`
		} `json:"thread_settings"`
		Usage *counters
		Info  *struct {
			Total *counters `json:"total_token_usage"`
			Last  *counters `json:"last_token_usage"`
		}
	}
}

func (l *ledger) codex(path string) error {
	var prev counters
	var provider, model, tier string
	session := path
	type sample struct {
		id string
		e  event
	}
	var legacy []sample
	var recorded bool
	err := lines(path, func(r rolloutLine) {
		p := r.Payload
		switch {
		case r.Type == "session_meta" || r.Type == "turn_context":
			if r.Type == "session_meta" {
				session = first(p.ID, session)
			}
			model, provider, tier = first(p.Model, model), first(p.ProviderID, p.Provider, provider), first(p.Tier, tier)
			return
		case p.Type == "thread_settings_applied":
			s := p.Settings
			model, provider, tier = first(s.Model, model), first(s.Provider, provider), first(s.Tier, tier)
			return
		}
		profile := first(p.ProviderID, p.Provider, provider)
		switch profile {
		case "", "openai":
			profile = "personal-chatgpt"
		case "azure", "foundry":
			profile = "work-foundry"
		}
		e := event{source: usage.ToolCodex, profile: profile, model: first(p.Model, model), tier: first(p.Tier, tier), at: r.Timestamp}
		var c counters
		id := p.Response
		switch {
		case r.Type == "token_usage_record" && p.Usage != nil:
			recorded = true
			c = *p.Usage
		case p.Type == "token_count" && p.Info != nil && !recorded:
			if p.Info.Total != nil {
				t := *p.Info.Total
				if t == prev {
					return
				}
				if t.In < prev.In || t.Out < prev.Out {
					prev = counters{}
				}
				c = counters{t.In - prev.In, t.Read - prev.Read, t.Write - prev.Write, t.Out - prev.Out, t.Think - prev.Think}
				prev = t
			} else if p.Info.Last != nil {
				c = *p.Info.Last
			}
		default:
			return
		}
		if c.In+c.Out == 0 {
			return
		}
		if id == "" {
			id = fmt.Sprintf("%s/%d/%v", session, r.Timestamp.UnixNano(), c)
		}
		e.Metrics = usage.Metrics{Input: c.In, Cached: c.Read, CacheWrite: c.Write, Output: c.Out, Reasoning: c.Think}
		if recorded {
			l.put(id, e)
		} else {
			legacy = append(legacy, sample{id, e})
		}
	})
	if !recorded {
		for _, s := range legacy {
			l.put(s.id, s.e)
		}
	}
	return err
}
