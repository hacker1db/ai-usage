# Local usage accuracy

```sh
make accuracy
TZ=America/Los_Angeles go run ./cmd/ai-usage accuracy -days 30 -end 2026-12-17 -json
go test ./internal/accuracy
```

The default table covers 30 complete local days. The end date is exclusive. Add `-daily` for model rows by day. Source and grand totals use `*` and span the window. JSON goes to stdout, diagnostics to stderr. Both can contain local model and profile labels. Keep raw output private.

## How to compare runs

Use the same time zone, dates, reference rates and retained logs. Check truth counts before attributing a change to code. Files may expire between runs. The harness catches replacements and truncation during the comparison, but live directories and SQLite reads are not an atomic snapshot.

Independent readers reduce raw events by message or response ID, retaining the largest usage and first observed timestamp. Codex prefers response records per file. Otherwise it differences cumulative counters, handles resets and falls back to per-turn usage. Without IDs it keys on session, timestamp and counts.

Copilot uses session and event ID or row ID, Antigravity uses response or conversation and step.

Proxy logs without IDs count each request. M365 exposes only daily action counts. A missing source or empty window has no observations. Truncated final JSON fragments are ignored. Other decode failures stop the comparison.

- Ordinary relative error is absolute difference divided by truth. Zero denominators yield JSON null.
- `token_weighted` sums absolute differences per day, source, profile, model and disjoint class, divided by truth input plus output. Classes are fresh input, reads, short and long writes, visible output and reasoning. Reclassification affects both classes. `total` counts each token once.
- `cost_weighted` sums absolute daily model errors before division. Ordinary `cost` compares summed USD. Missing production prices contribute zero on the collected side. Unknown reference prices exclude the affected model-day from both sides and appear in `unpriced_tokens`.
- Use `1 - candidate / baseline` on each weighted relative error. A 75% reduction requires at most 0.047414% token error and 1.5008833% cost error on the baseline corpus.

## Price basis

Reference rates frozen on 2026-12-17 come from [Anthropic](https://platform.claude.com/docs/en/about-claude/pricing), [OpenAI](https://developers.openai.com/api/docs/pricing), [Google](https://ai.google.dev/gemini-api/docs/pricing), [SubQ](https://docs.subq.ai/using-the-api/release-notes/) and [GitHub](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing).

The comparison uses API-equivalent list prices, even for subscription profiles. It applies context thresholds per request, assumes standard speed and short writes when unspecified, and uses reported Copilot credits when available. Check tier diagnostics against the corresponding cost delta. Proxy and client views may overlap. Do not treat their sum as spend.

For a separate `bill_gap`, pass `-bill` a saved USD JSON report from `ai-usage cost` and select its full month under `TZ=UTC`. Azure compares work Foundry client usage, GitHub compares Copilot. Match the account and resources yourself. Net charges can differ through allowances, other clients and discounts. This optional comparison never fetches credentials or enters the accuracy score.

## Baseline

Collectors and pricing at `509b5751371d8a280b3a288142cfb1f2be79cc4d`, November 17 through December 16, 2026, Pacific time. Two consecutive JSON runs matched.

| Source | Requests | Truth tokens | Weighted token error | Truth USD | Collected USD | Cost error |
|---|---:|---:|---:|---:|---:|---:|
| Claude | 19,372 | 4,267,899,047 | 0.205680% | 2,243.0319 | 2,240.6044 | 0.108220% |
| Codex | 1,663 | 173,669,816 | 0% | 215.8024 | 171.6375 | 20.465412% |
| Antigravity | 1,261 | 217,009,713 | 0% | 107.4935 | 0 | 100% |
| Pi | 161 | 17,243,348 | 0.520618% | 0.2565 | 0.2565 | 0% |
| All | 22,457 | 4,675,821,924 | 0.189656% | 2,566.5843 | 2,412.4985 | 6.003533% |

Input, cache reads, cache writes and requests matched. Claude missed 630 output tokens and 4,389,418 reasoning tokens. Pi missed 44,886 reasoning tokens. Reasoning is included in output. Missing Gemini and GPT prices account for $151.6583, long Haiku prompts for $2.4148 and partial Claude output for $0.0126. Reference rates were unavailable for 30,172,263 tokens.

Copilot, gateway, Foundry proxy and M365 had no observations. Outside the collectors, OpenCode and Claude desktop agent logs had no in-window usage. Grok, Ollama and desktop chat usage could not be quantified. T3 provider storage contained Antigravity, already covered. No provider invoice was used.
