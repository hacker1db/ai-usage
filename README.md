# ai-usage

Tracks local AI token usage across Claude Code, Codex CLI, GitHub Copilot CLI, and
foundry-entra-proxy. It is one Go module that uses only the standard library and has no build step
beyond `go build`:

| Binary | What it does |
|---|---|
| `ai-usage serve` | Live web dashboard on a loopback address (default <http://127.0.0.1:8790>) |
| `ai-usage tui` | The same dashboard in the terminal: braille line charts, block-stacked bars, heatmap |
| `ai-usage report` | Dated `report.md`, `usage.json`, `usage.csv` per tool, profile, model, and day |
| `foundry-entra-proxy` | Loopback proxy for Entra-only Azure AI Foundry deployments ([docs](docs/foundry-entra-proxy.md)) |
| `ai-gateway` | Loopback API gateway: one key and endpoint for local tools (Caido, scripts) in OpenAI or Anthropic format, routed to Foundry, GitHub Models, or API-key accounts, with usage logged for `ai-usage` ([docs](docs/ai-gateway.md)) |

Every tool's logs are read read-only. Only counters, model names, timestamps, session ids, and
(for session detail) redacted titles, prompts, file paths, and commands are kept.

Homebrew formulas live in `Formula/`. Each release updates them to its tarball (`formulas.yml`), so
`brew update` picks up new versions:

```zsh
brew tap hacker1db/ai-usage https://github.com/hacker1db/ai-usage
brew install hacker1db/ai-usage/ai-usage hacker1db/ai-usage/foundry-entra-proxy
```

```zsh
make build                     # bin/ai-usage, bin/foundry-entra-proxy, bin/ai-gateway
make check                     # gofmt, vet, race tests, JS syntax check, stdlib-only rule, govulncheck
make lint                      # golangci-lint and the app.js type check (see Development)
bin/ai-usage serve             # web dashboard in the foreground; prints the URL and opens it (-open=false to skip)
bin/ai-usage tui               # terminal dashboard (reads the running dashboard, else collects locally)
bin/ai-usage report -days 7 -print
```

## What it tracks

| Tool | Profile label | Local source (read-only) | Notes |
|---|---|---|---|
| Claude Code | `personal` | `~/.claude-personal/projects/**/*.jsonl` | Personal Claude subscription |
| Claude Code | `work-subscription` | `~/.claude-subscription/projects/**/*.jsonl` | Work Claude subscription |
| Claude Code | `work-foundry` | `~/.claude-foundry/projects/**/*.jsonl` | Claude on Azure AI Foundry |
| Claude Code | `legacy` | `~/.claude.retired-*/projects/**/*.jsonl` | The single `~/.claude` dir before the profile split |
| Claude Code | `no-profile` | `~/.claude/projects/**/*.jsonl` | Sessions launched without `CLAUDE_CONFIG_DIR`; should stay empty |
| Codex CLI | `personal-chatgpt` / `work-foundry` | `~/.codex/sessions`, `~/.codex/archived_sessions` | Profile comes from the session's `model_provider` |
| GitHub Copilot CLI | `github-copilot` | `~/.copilot/session-store.db` | Read with `/usr/bin/sqlite3 -readonly`, so there's no driver dependency |
| Google Antigravity CLI | `google` | `~/.gemini/antigravity-cli`, `~/.t3/userdata/providers/antigravity/*/antigravity-acp` (`conversations/*.db`) | One SQLite store per conversation; token usage is decoded from protobuf metadata. Titles from `conversation_summaries.db`, prompts from `history.jsonl`. Models without a built-in price (Gemini) need a `pricing.json` entry, e.g. `"gemini-*"` |
| Pi agent | provider (e.g. `subq`, `fleet-local`) | `~/.pi/agent/sessions/**/*.jsonl` (`$PI_CODING_AGENT_DIR`, `-pi-home`) | Per-turn usage from Pi's default session dir (custom `--session-dir` / `settings.sessionDir` outside `<agentDir>/sessions` are not scanned); SubQ models (`subq-savant-1.4`, `subq-snap-1.3`) use published pay-as-you-go rates. Dashboard tab **Pi** |
| Microsoft 365 Copilot | `work-m365` | `~/.local/share/ai-usage/m365-copilot.json`, written by `ai-usage m365-sync` | Daily Copilot action counts from the Graph usage report; requests only, no tokens. See below |
| foundry-entra-proxy | client User-Agent | `~/Library/Logs/foundry-entra-proxy/proxy.log` | Cross-check only, **not** added to totals (overlaps Codex `work-foundry`) |
| ai-gateway | gateway provider | `~/Library/Logs/ai-gateway/gateway.log` (`-gateway-log`) | Counted in totals; model is the upstream model, so it is priced. Dashboard tab **Gateway** |

Metrics per row: sessions, requests, input, cached, output, reasoning, total. Input includes
cached and cache-write tokens for every tool, so `total = input + output`. Reasoning is a subset of
output (OpenAI, Copilot, and Antigravity thinking tokens); Claude transcripts don't report it. Copilot rows also carry
`copilot_aiu` (`total_nano_aiu / 1e9`), a local estimate only.

The proxy writes its request lines through the `internal/proxylog` contract, which the collector
reads back, and a test pins the round trip. Renaming a field on one side fails the build or that
test instead of silently dropping usage.

## Dashboard (web and terminal)

Both front ends draw the same typed chart models from `internal/view`, so they always agree. Colors
come from one validated palette (`internal/palette`): fixed categorical slots per tool and profile
(colorblind-safe for adjacent pairs, light and dark), a gold-to-indigo sequential ramp for magnitude
(lightness falls monotonically), decorative accents that never encode data, and
reserved status colors that always carry an icon and a label.

- **Controls:** tab (All, Claude, Codex, Copilot, Antigravity, Foundry), profile (see below), metric (total, uncached = input -
  cached + output, output, requests), burn-rate window (1h/3h/6h), and range (24h hourly, 7d in
  4-hour buckets, 30d daily). On the web these are links (`/?tab=foundry&range=30d` bookmarks a
  view). In the TUI they're keys: `tab`/`1-9`, `m`, `r`, `b`, `s`, `p`/`P` profile, `f` refresh,
  `j/k` scroll, `o` ownership filter, `?` help, `q` quit.
- **Profile filter:** a chip bar under the controls narrows every chart, card, and session list
  to one profile (`?profile=claude-code:personal`) or a named group you define under `profiles:`
  in `projects.yaml` (`?profile=work`). It combines with the tab. Each chip shows its series
  colors and its usage in range.
- **Overview:** range total, today, burn rate, month (or budget period) to date, and a cumulative
  curve with the projection to the period end at the trailing 7-day average. Hover shows any hour.
- **Where the tokens went:** the top sessions by the selected metric, with their share of the range.
- **Usage by profile:** stacked buckets per profile, with a table view.
- **When you work:** a weekday × hour heatmap of the metric, with the busiest hour called out.
- **Token mix:** per profile, cache reads vs fresh input vs output, with the cache-hit rate. Cache
  reads are far cheaper than fresh input, so this shows where long sessions are reusing context.
- **Profiles:** a card per profile with sparkline, share, top models, and its budget meter.
- **Work:** projects (tokens and active time per repository, stacked by profile), a searchable
  session list, and the optional ai-work-report workstreams overlay. Click a session for its
  prompts, files changed, commands, tools, models, and Copilot refs (`/session?key=...`). Titles
  come from each tool (Claude AI titles, Copilot summaries, Codex thread names), else the first
  prompt, with secrets redacted. Active time counts 5-minute slots with activity.
- **Ownership:** each session's repository labeled `personal` or `org` (or your own labels), with
  usage, sessions, and projects per label. Pick a label to filter the Work section to it
  (`/?own=personal`, `o` in the TUI). See [Ownership](#ownership).
- **Sources:** collector status, history-store health, and a daily proxy vs Codex Foundry chart.

The web page is server-rendered HTML with inline SVG. About 200 lines of plain JS (`internal/web/static/app.js`,
`@ts-check` typed) add tooltips, the crosshair, live refresh (it polls `/api/etag` every 10 s and
swaps the page body when the snapshot changes), the session filter, and a theme toggle. The page
also works without the script. Responses of 1 KB or more are gzip-compressed for clients that accept
it. The TUI uses raw termios ioctls (darwin and linux), an alternate screen, 24-bit color,
`NO_COLOR`, and `-theme light`. Use `-once` to print a single frame, for example
`ai-usage tui -once -color never | less`.

### Ownership

A session's owner is the GitHub user or org in its repository's remote URL. The remote comes from
the repo's `.git/config` (bare-clone and worktree layouts included), or from the repository the tool
reported (Copilot, Codex).

- **Built-in rule:** if the owner is a GitHub **user** account, the repo is `personal`. If it's an
  **organization**, hosted elsewhere (such as Azure DevOps), or has no remote, it's `org`. The
  account type comes from `gh api users/<owner>` once per owner, using gh's existing login. It is
  cached in `owners.json` in the data dir for 90 days, so only new owners trigger a lookup.
  Without gh the lookup fails quietly and those repos fall back to `org`.
- **Exceptions:** add `~/.config/ai-usage/projects.yaml` (or `-projects`, `$AI_USAGE_PROJECTS`).
  See [projects.example.yaml](projects.example.yaml). Map labels to `owners`, `repos`
  (`owner/name` or `name`, `*` globs), or `paths` (folders, even ones that aren't repos). The most
  specific match wins: repos, then the longest path, then owners. Sessions that nothing matches still
  get the built-in rule unless you set `default:`, which turns it off. Up to 8 labels. Edits apply
  on the next refresh.

```yaml
labels:
  shared:
    owners: [Example-Corp-Shared]
  personal:
    paths: [~/Developer/sites]
```

The same file defines the dashboard's **profile filters**. Each entry names a group of
`tool:profile` series (or a bare profile name, matching any tool), with `*` globs, up to 12:

```yaml
profiles:
  personal: [claude-code:personal, codex:personal-chatgpt]
  work: [claude-code:work-*, codex:work-foundry, copilot:*]
  foundry:
    label: Azure Foundry
    match: [work-foundry]
```

A broken `profiles:` section only drops the profile filters (with a warning on the dashboard).
The ownership rules still apply.

The file is a YAML subset, parsed without a dependency: mappings, `- item` and `[a, b]` lists,
quoted strings, and comments. Anything else (anchors, `{}` maps, `|` blocks) is an error with a
line number. A broken file falls back to the built-in rule and shows the error on the dashboard.
Ownership totals come from sessions, so they cover the Work section; the hourly charts above it
aren't split by repository.

### Files

| Path | What | Override |
|---|---|---|
| `~/.local/share/ai-usage/hourly.json` | History store | `-data-dir`, `$AI_USAGE_DATA_DIR` |
| `~/.local/share/ai-usage/work-report/` | ai-work-report overlay | `-data-dir` |
| `~/.config/ai-usage/dashboard.json` | Optional budgets ([example](dashboard.example.json)) | `-config`, `$AI_USAGE_CONFIG` |
| `~/.config/ai-usage/projects.yaml` | Optional ownership exceptions ([example](projects.example.yaml)) | `-projects`, `$AI_USAGE_PROJECTS` |
| `~/.local/share/ai-usage/owners.json` | Cached GitHub user/org answers | `-data-dir` |

The history format is unchanged from the Python version, so an existing `hourly.json` can be
copied into the data dir as is.

- **History store:** every collection merges into `hourly.json`, so usage survives Claude Code's
  transcript cleanup (`cleanupPeriodDays`) and deleted Codex rollouts. A past hour only grows: a
  live row with fewer requests than the stored one means transcripts were deleted, so the stored
  row is kept. The TUI opens the store read-only when it collects locally, so it never races the
  dashboard's writes.
- **Fast refreshes:** transcripts are parsed in parallel and cached by size and mtime, so a refresh
  re-reads only new or growing files.
- **Budgets:** set token budgets per `tool:profile` with a `day`, `week`, or `month` period.
  Profile cards then show a meter and whether the projection exceeds the budget. A tab whose
  profiles all have matching budgets shows the budget line on the overview chart.
- **ai-work-report overlay:** run the skill with its workdir set to the data dir's `work-report/`
  folder. The dashboard reads `classified.json` and `narrative.json` (Workstreams card, estimated
  hours saved, a Workstream column) and serves `ai-work-report.html` at `/report` in a CSP sandbox.

### Security

The server binds loopback only. It rejects non-loopback peers and any request whose `Host` header
isn't its own listener (DNS rebinding), and it requires a custom header for `POST /api/refresh`, so
other sites can't trigger it. It sends a strict CSP (`script-src 'self'`, `style-src 'self'`, no
inline styles: chart colors are CSS classes) and escapes every value through `html/template` or the
SVG builder. Tooltip data is rendered with `textContent` only.

## Report

```zsh
bin/ai-usage report                    # last 30 days -> reports/<today>/
bin/ai-usage report -days 7 -print     # also print the markdown
bin/ai-usage report -h
```

Flags: `-claude DIR=LABEL` (repeatable, replaces the default profile list), `-codex-home`,
`-copilot-db`, `-antigravity-home`, `-pi-home`, `-proxy-log`, `-out`. `reports/` is gitignored, and re-running on the same day
overwrites that day's folder. The Go port matches the earlier `collect.py` exactly on the same logs:
every daily row, every metric, and byte-identical markdown.

## Plan cost

`plan-cost` totals the tokens and estimated dollar cost of sessions you name. Plan Manager calls it
(`plan usage cost`, `plan archive`) for the sessions linked to a plan; it works on its own too.

```zsh
bin/ai-usage plan-cost -session 'claude-code|personal|<id>' -session <bare-codex-id>
bin/ai-usage plan-cost -session a,b,c -json            # machine-readable, schema "version": 1
bin/ai-usage plan-cost -session a -strict              # exit 3 when the summary is incomplete
```

A session is `tool|profile|id` (as shown on the dashboard) or a bare id that matches exactly one
session; an ambiguous bare id is an error. The full log history is read, so a session that began
long ago is counted whole. Claude Code subagent usage is logged under its parent session and is
included; a delegated Codex or Copilot session is its own session and must be linked separately.

Prices come from `~/.config/ai-usage/pricing.json` (`-pricing` overrides), in USD per million
tokens. Copy `pricing.example.json` and fill in the rates from each provider's price page. Every
model needs all four rates (`input`, `cached_input`, `cache_write`, `output`); a key ending in `*`
matches by prefix, and an exact key or the longer prefix wins. `input` is charged only on input that
was neither a cache read nor a cache write. A model shown with `[long]` (see Usage at API prices)
uses the exact `[long]` key when the file has one, else the base model's rates.

The result is an **estimate** from local logs and your price table, not a bill. It is marked
`"complete": false` whenever a session is missing (logs pruned or linked wrong), a model has no
price, the pricing file is absent, or a source failed to read. Then `estimated_cost_usd` is `null`
and `priced_cost_usd` holds the priced part, a lower bound; gaps are never counted as zero.

## Relationship to the ai-work-report skill

This repo is the deterministic numbers layer: nothing here calls a model. The skill
(`skills/ai-work-report` in `~/Developer/skills`) builds the narrative report (workstreams, time
saved, cost). The dashboard overlays its output when present. Ideas reused from its
`claude_digest.py` include per-profile `CLAUDE_CONFIG_DIR` reading, `~/`-relative paths, the secret
patterns, and keeping usage data out of git.

## Cross-checks and gaps

- `ccusage` (optional, needs network; pin versions):
  `CLAUDE_CONFIG_DIR=~/.claude-personal,~/.claude-subscription,~/.claude-foundry npx ccusage@<version> daily`.
  ccusage merges profiles, so use this repo for per-profile separation.
- Copilot premium-request billing is authoritative only in GitHub billing
  (`gh api /users/<login>/settings/billing/premium_request/usage` with the right token scope).
- Copilot in VS Code keeps no local token usage. Codex `history.jsonl` holds prompt text only and
  is not read.

### Provider reconciliation

`ai-usage reconcile` compares what ai-usage collected with what each provider reports for the
signed-in account, over the last 30 complete UTC days (`-days`). It only reads, through sign-ins
that already exist (`gh`, `az`, `gcloud`), and never reads credential files.

| Provider | Provider figure |
| --- | --- |
| GitHub Copilot | `gh api` enhanced billing usage: gross USD and AI credits |
| Azure Foundry | Cost Management cost, Azure Monitor `InputTokens` and `OutputTokens` |
| Gemini API | Cloud Monitoring token metrics in projects with the Gemini API enabled |
| Microsoft 365 Copilot | Graph usage report actions, against the `m365-sync` store |
| Claude plans, ChatGPT Codex, Antigravity, SubQ | none reachable; local tokens only |

Each run prints local and provider figures, the difference, and a status (`match`, `drift`,
`blocked` with the sign-in to fix, or `unreachable`). It stores the snapshot in
`~/.local/share/ai-usage/reconcile/<date>.json` and `latest.json`; a rerun on the same day
replaces that day's file. `-rows` prints JSON lines in the accuracy-harness row shape.

The dashboard, TUI and report read `latest.json`: the Sources section gets one
`provider check · <provider>` row per provider (match, drift, or the sign-in to fix), and
provider-reported tokens that no local log recorded (per UTC day and model, today Gemini API only)
are added under the `provider-gap` tool so totals match the provider. Rerun `reconcile` after a
local log starts covering that usage; a snapshot older than seven days is flagged.

## Provider billing costs

`ai-usage cost` retrieves provider-reported billing usage as JSON, independently of
local token logs. It uses existing `az login` / `gh auth login` credentials and does
not store tokens, change subscriptions, or make purchases. Each invocation queries
one explicit account and month; amounts are not combined across currencies or with
token-derived estimates. Errors exit nonzero without emitting a misleading zero report.

```sh
ai-usage cost -provider azure                 # current az subscription, all Foundry accounts
ai-usage cost -provider copilot               # the logged-in gh user
ai-usage cost -provider copilot -github-scope organizations -github-account YOUR-ORG -month 2026-11
```

Azure uses Cost Management `ActualCost`, aggregated daily as `PreTaxCost`, filtered
by the specified Cognitive Services account resource IDs (comma-separated for several).
Use billing-reader access on the selected subscription. Resource filtering can omit
marketplace or other charges not attributed to those resource IDs; this is not a complete
subscription invoice. The API returns billing currency, which is preserved per item.
Continuation pages are followed only within the selected subscription's query endpoint.

Copilot defaults to the AI-credit billing endpoint. Use `-github-mode premium_request`
for premium-request billing. These modes are alternatives and must not be added together.
The result uses `netAmount`, after provider discounts, in USD. It excludes subscription
seat fees and taxes. Organization-managed licenses require the organization's billing
scope and appropriate permissions; personal endpoints do not include that usage.
An empty successful report means no returned metered usage, not a free subscription.

Provider data may be delayed or adjusted and is not proof of a finalized or paid invoice.
Reports include account, month, retrieval time, and their accounting basis.

### Costs in the dashboard and TUI

No configuration is needed. `serve` and `tui` show a **Costs** section near the top for the
billing accounts found on this machine:

- **Azure Foundry** when a Claude profile (`ANTHROPIC_FOUNDRY_RESOURCE` / `ANTHROPIC_FOUNDRY_BASE_URL`
  in its `settings.json` or the environment) or a Codex home (Azure `base_url` hosts in
  `config.toml`) uses a Foundry endpoint and the `az` CLI is installed. The matching resource and
  its subscription are found with Azure Resource Graph, wherever they live.
- **GitHub Copilot** for the logged-in `gh` user when the `gh` CLI is installed and Copilot CLI has
  been used here.

Each account is one card: the current UTC month's spend, a projection, the previous month, a daily
sparkline (Azure), and the biggest models/SKUs/resources. A Copilot seat assigned by an
organization is billed to that organization's pooled AI credits, so GitHub reports no metered
usage on your personal account and won't filter organization usage by user. For that case the card
shows your usage from Copilot's local AI-credit log at GitHub's published $0.01 per credit.

To override detection, add a `billing` list to `dashboard.json` (an empty list turns costs off):

```json
{ "billing": [ { "provider": "azure" }, { "provider": "copilot" } ] }
```

Set `label`, `endpoints`, `subscription`, `resources`, `github_scope`, `github_account` (required
for organizations), or `github_mode` only to override the defaults. `subscription` alone reports
every Foundry account in that subscription.

### Usage at API prices

Below the billing cards, **Usage at API prices** prices every profile's logged tokens at the
providers' public pay-as-you-go rates (`internal/pricing`, with the date and source pages): fresh
input, cache reads, 5-minute and 1-hour cache writes, and output are priced separately. Copilot
rows use their logged AI credits. Requests over a model's long-context threshold (Claude Haiku 5.5
prompts over 100,000 tokens; OpenAI requests over 272,000 input tokens) are priced at the long-context
rates and shown as the model name with `[long]`. It follows the tab and profile filters and shows, per profile,
the selected range, month to date, a projection, and the previous month; the Models table and the
hero show the same estimate. Personal subscriptions (Claude Pro/Max, ChatGPT) are flat-rate, so
there it's the value of the usage, not money spent. Models without a public price are listed and
left out.

Before querying, ai-usage checks the login and token scopes. When something is missing, the
dashboard, TUI, and `ai-usage cost` show the exact fix, for example:

| Problem | Fix shown |
| --- | --- |
| gh token lacks the `user` scope (personal billing) | `gh auth refresh -h github.com -s user` |
| gh names another missing scope | `gh auth refresh -h github.com -s <scope>` |
| gh not logged in | `gh auth login -h github.com` |
| Azure sign-in expired | the `az logout && az login --tenant … --scope …` command az suggests |
| Azure not signed in | `az login` |
| No cost access on the subscription | ask an owner for the **Cost Management Reader** role |
| Foundry resource not visible to you | ask for **Reader** and **Cost Management Reader** on its subscription |
| Resource Graph extension missing | `az extension add --name resource-graph` |
| Azure or GitHub rate limit (429) | nothing: the last good figures stay up and the query backs off |

#### Staying inside provider rate limits

Billing is queried in the background on each provider's cadence, not on every token collection:

| What | Refreshed every | Why |
| --- | --- | --- |
| Azure, month in progress | 4 hours | Cost Management refreshes cost data about every four hours, and its query quota (12 per 10 s, 60 per minute, 600 per hour) is shared by the whole tenant, including the portal's Cost analysis |
| Copilot, month in progress | 1 hour | far below GitHub's 5,000 requests per hour |
| Either, previous month | 24 hours | a closed month barely changes |

`billing_refresh_minutes` in `dashboard.json` overrides the month in progress (minimum 30).
Queries run one at a time, 15 seconds apart. A rate-limited or failed query backs off 5, 10, 20 …
minutes up to 2 hours, with jitter, or for the provider's own retry-after when it gives one.
Meanwhile the card keeps the last good report with a normal status and its next update time; a
rate limit is only shown when there is no data yet. Results and back-off live in `billing.json`
in the data folder, shared under a file lock, so restarts, `tui -local`, and a second dashboard
reuse fresh results instead of querying again. Costs are not filtered by tab or profile and are
never added to token counts.

## Development

`make check` is the local gate, and CI runs the same checks: gofmt, `go vet`, race tests, a
`node --check` of `app.js`, the stdlib-only dependency rule, and `govulncheck ./...` when it is installed
(`go install golang.org/x/vuln/cmd/govulncheck@latest`). CI installs a pinned govulncheck.

`make lint` runs static analysis and type checking:

- `golangci-lint` v2 with [`.github/linters/.golangci.yml`](.github/linters/.golangci.yml):
  govet (all analyzers but fieldalignment and shadow), staticcheck, errcheck, ineffassign, unused,
  gosec, bodyclose, errorlint, misspell, a light revive set, and gofmt/goimports. Suppressions name
  the linter and a reason (`//nolint:gosec // G602: ...`); prefer a fix.
- `tsc --noEmit --checkJs --strict` over `internal/web/static/app.js` (it carries `// @ts-check`),
  with a pinned TypeScript run through `npx`; no `package.json` is needed.

CI's `lint-go` job runs `make lint-go` (golangci-lint). Its `lint` job runs `make typecheck-js` and
`make lint-repo`, which checks everything that is not Go: actionlint and zizmor on `.github/`,
shellcheck, shfmt and an executable-bit check on tracked `*.sh` files (shfmt follows
[`.editorconfig`](.editorconfig)), markdownlint, yamllint, ESLint on JSON, EditorConfig, and
gitleaks. The linters are pinned one by one in [`.github/linters/`](.github/linters) next to their
configs: release binaries by SHA-256 in `tools.txt` (installed by
[`scripts/install-linters.sh`](scripts/install-linters.sh), Linux x86-64), yamllint in
`requirements.txt`, and the Node linters in `node/package-lock.json`. To update a binary, change its
URL and checksum in `tools.txt`. Linter tools are CI-only; the Go module itself stays stdlib-only.

Tests beyond `make check`:

- `make coverage` writes `coverage.html` and enforces an 85% statement floor on `internal/gateway`.
- `make test-integration` runs `ai-gateway` and `ai-usage` end to end against fake upstreams; with
  `npm ci --prefix test/sdk` first it also drives the gateway with the official OpenAI and
  Anthropic SDKs (pinned by `test/sdk/package-lock.json`; test-only, never shipped).

CI runs both as the `coverage` and `integration` jobs and keeps the HTML report and the
integration log as artifacts. The race tests run once per CI run, in `coverage`; the `check` job runs
the rest of `make check` (`make check-static`). Each Go job has its own build cache
([`.github/actions/go`](.github/actions/go/action.yml)), keyed on the Go sources.

The repo's [`.mcp.json`](.mcp.json) adds a pinned, headless Playwright MCP server, which agents
use to screenshot the dashboard and test reports for pull requests. It drives Playwright's own
Chromium (not Google Chrome); install it once with `npx -y playwright@1.64.1 install chromium`.
Screenshots land in `reports/screenshots/`, which is git-ignored.

## Releases

Every push to `main` runs [`release.yml`](.github/workflows/release.yml): the same jobs as
pull requests ([`ci.yml`](.github/workflows/ci.yml)), then a release decision made by
[`scripts/nextversion`](scripts/nextversion/main.go) from the commits since the newest `vX.Y.Z`
tag. Install with `brew install hacker1db/tap/ai-usage hacker1db/tap/foundry-entra-proxy`; both
formulas build from the same release tarball.

### Version policy

Versions are `vMAJOR.MINOR.PATCH` with no pre-release suffixes. The bump is the largest one any
non-merge commit since the last tag asks for, read from its [Conventional Commits](https://www.conventionalcommits.org/)
header and footers:

| Commits since the last tag | Bump | Example from `v0.2.0` |
|---|---|---|
| `type!:` or a `BREAKING CHANGE:` footer | major; minor while the major version is 0 | `v0.3.0` (`v2.0.0` from `v1.4.2`) |
| `feat:` | minor | `v0.3.0` |
| `fix:`, `perf:`, `refactor:`, `build:`, `revert:`, and messages that are not Conventional Commits | patch | `v0.2.1` |
| only `docs:`, `chore:`, `ci:`, `test:`, `style:` | no release | |

With squash merges the pull request title is the commit message, so title PRs accordingly.
Run the `release` workflow by hand (Actions, `release`, Run workflow) with `bump` set to `patch`,
`minor`, or `major` to release when the commits would not, or to choose the bump.

The run is idempotent and serialized:

- One `release` run at a time; a pending run is replaced by a newer push, which covers it.
- A commit that already carries a version tag is never tagged again. If you push a tag by hand
  (for example one signed with `git tag -s`), the workflow publishes that tag's release and
  notifies the tap instead of cutting a new version. Tags the workflow creates are lightweight
  tags made through the GitHub API, so they are not signed.
- Re-running an old run after newer releases exist does nothing (`superseded`).
- If the release exists already, publishing is skipped and the tap is notified again; the tap
  ignores versions it already has.

### Homebrew tap notification

After publishing, the workflow sends a `repository_dispatch` (`ai-usage-release`) to
[hacker1db/homebrew-tap](https://github.com/hacker1db/homebrew-tap), whose `bump formulas`
workflow updates both formulas within a minute or two. The tap still polls every six hours, so a
missing or failed dispatch only delays the update. Without the token below, the release still
succeeds and the run shows a warning.

Setup (once, by a repository admin):

1. Create a [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new):
   resource owner `hacker1db`; **Only select repositories**: `hacker1db/homebrew-tap` only;
   repository permissions: **Contents: Read and write** (required by the dispatch API; Metadata
   read-only is added automatically); nothing else. Give it an expiry and a calendar reminder.
2. Store it as an Actions secret in this repository without echoing it:
   `gh secret set TAP_DISPATCH_TOKEN -R hacker1db/ai-usage` and paste at the prompt.
3. Check it on the next release: the `Notify homebrew-tap` step prints
   `dispatched ai-usage-release for vX.Y.Z` and a `bump formulas` run (event
   `repository_dispatch`) starts in the tap. A warning there instead means the secret is missing.

When the token expires, the step fails with a `homebrew-tap not notified` error; the release
itself is already published and the six-hour poll catches up. Rotate the token and repeat step 2.

## Microsoft 365 Copilot

Graph reports no Copilot tokens, and no local logs exist, so this source counts Copilot *actions*
per day (one request each, zero tokens) with the apps used as the session's tools. `ai-usage
m365-sync` fetches them from the beta Graph report `getMicrosoft365CopilotUsageUserDetailByDate`
and merges them into the store; the dashboard only reads the store and never calls Graph.

Requirements: `az login` to the work tenant, a token for Graph with `Reports.Read.All` (admin
consent), and, for a signed-in user, an Entra reporting role such as Reports Reader. The report
covers its latest refresh date and the seven days before it, lags 24-72 hours, and is keyed by
UPN, so a tenant that conceals user names in reports returns no rows for you. Run the sync daily
(cron or launchd) to keep history; older days stay in the store.

```zsh
bin/ai-usage m365-sync                       # UPN and tenant from the Azure CLI
bin/ai-usage m365-sync -upn me@contoso.com -tenant <tenant-id>
```
