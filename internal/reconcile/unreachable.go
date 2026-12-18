package reconcile

import (
	"context"

	"ai-usage/internal/usage"
)

type unreachable struct {
	source, profile, authority, message string
	match                               func(usage.Key) bool
}

type Unreachable struct{}

func (Unreachable) Name() string { return "unreachable" }

var unreachables = []unreachable{
	{source: "claude-subscription", profile: "personal, work-subscription",
		authority: "none: Claude plan usage is shown only inside the signed-in app (/usage)",
		message:   "Anthropic exposes subscription usage only to the signed-in Claude app; reading its stored credential is out of bounds, so local logs are the only figure",
		match: func(k usage.Key) bool {
			return k.Tool == usage.ToolClaude && k.Profile != "work-foundry"
		}},
	{source: "chatgpt-codex", profile: "personal-chatgpt",
		authority: "none: ChatGPT plan usage is shown only inside the signed-in app",
		message:   "OpenAI exposes ChatGPT-plan Codex usage only to the signed-in app; Codex logs carry rate-limit percentages but no provider token totals",
		match: func(k usage.Key) bool {
			return k.Tool == usage.ToolCodex && k.Profile != "work-foundry"
		}},
	{source: "antigravity", profile: "google",
		authority: "none: Antigravity runs in Google-managed projects outside the signed-in account",
		message:   "Antigravity usage is billed to a Google-managed project, so the gcloud account sees no Monitoring or Billing data for it",
		match:     func(k usage.Key) bool { return k.Tool == usage.ToolAntigravity }},
	{source: "subq", profile: "pi",
		authority: "none: no usage API reachable without the provider API key",
		message:   "SubQ and other Pi providers expose usage only with their API key, which ai-usage does not read",
		match:     func(k usage.Key) bool { return k.Tool == usage.ToolPi }},
}

func (Unreachable) Fetch(_ context.Context, w Window, l Local) []Result {
	out := make([]Result, 0, len(unreachables))
	for _, u := range unreachables {
		out = append(out, Result{Source: u.source, Profile: u.profile, Authority: u.authority, Login: LoginUnreachable,
			Message: u.message, LocalTokens: l.Sum(w, u.match).Metrics.Total})
	}
	return out
}
