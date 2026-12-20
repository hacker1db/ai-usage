package sources

import (
	"os"
	"path/filepath"
	"sort"
	"time"

	"ai-usage/internal/paths"
	"ai-usage/internal/usage"
)

type Options struct {
	Claude     []ClaudeDir
	CodexHome  string
	CodexExtra []string
	CopilotDB  string

	AntigravityHome  string
	AntigravityExtra []string
	PiHome           string
	ProxyLog         string
	GatewayLog       string
	M365Store        string // written by `ai-usage m365-sync`
	ReconcileFile    string
}

func DefaultOptions() Options {
	codex := os.Getenv("CODEX_HOME")
	if codex == "" {
		codex = "~/.codex"
	}
	piHome := os.Getenv("PI_CODING_AGENT_DIR")
	if piHome == "" {
		piHome = "~/.pi/agent"
	}
	return Options{
		CodexHome:        codex,
		CodexExtra:       DefaultCodexExtras(codex),
		CopilotDB:        "~/.copilot/session-store.db",
		AntigravityHome:  "~/.gemini/antigravity-cli",
		AntigravityExtra: DefaultAntigravityExtras("~/.gemini/antigravity-cli"),
		PiHome:           piHome,
		ProxyLog:         "~/Library/Logs/foundry-entra-proxy/proxy.log",
		GatewayLog:       "~/Library/Logs/ai-gateway/gateway.log",
		M365Store:        usage.Tilde(paths.M365Store()),
		ReconcileFile:    usage.Tilde(filepath.Join(paths.DataDir(), "reconcile", "latest.json")),
	}
}

func DefaultCodexExtras(primary string) []string {
	var out []string
	for _, pat := range []string{".codex-*", ".codex_*"} {
		m, _ := filepath.Glob(filepath.Join(usage.Home, pat))
		for _, p := range m {
			if isDir(filepath.Join(p, "sessions")) || isDir(filepath.Join(p, "archived_sessions")) {
				out = append(out, usage.Tilde(p))
			}
		}
	}
	sort.Strings(out)
	return dedupeHomes(append([]string{primary}, out...))[1:]
}

func (o Options) CodexHomes() []string {
	if o.CodexHome == "" {
		return dedupeHomes(o.CodexExtra)
	}
	return dedupeHomes(append([]string{o.CodexHome}, o.CodexExtra...))
}

func DefaultAntigravityExtras(primary string) []string {
	var out []string
	m, _ := filepath.Glob(filepath.Join(usage.Home, ".t3", "userdata", "providers", "antigravity", "*", "antigravity-acp"))
	for _, p := range m {
		if isDir(filepath.Join(p, antigravityConvDir)) {
			out = append(out, usage.Tilde(p))
		}
	}
	sort.Strings(out)
	return dedupeHomes(append([]string{primary}, out...))[1:]
}

func (o Options) AntigravityHomes() []string {
	if o.AntigravityHome == "" {
		return dedupeHomes(o.AntigravityExtra)
	}
	return dedupeHomes(append([]string{o.AntigravityHome}, o.AntigravityExtra...))
}

func dedupeHomes(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		resolved := usage.ExpandHome(p)
		if r, err := filepath.EvalSymlinks(resolved); err == nil {
			resolved = r
		}
		if !seen[resolved] {
			seen[resolved] = true
			out = append(out, p)
		}
	}
	return out
}

type Caches struct {
	Claude *FileCache[ClaudeFile]
	Codex  *FileCache[CodexFile]
	Pi     *FileCache[PiFile]
}

func NewCaches() *Caches {
	return &Caches{Claude: NewFileCache[ClaudeFile](), Codex: NewFileCache[CodexFile](), Pi: NewFileCache[PiFile]()}
}

func CollectAll(agg *usage.Aggregator, o Options, c *Caches) ([]Status, Stats) {
	if c == nil {
		c = NewCaches()
	}
	c.Claude.Start()
	c.Codex.Start()
	if c.Pi == nil {
		c.Pi = NewFileCache[PiFile]()
	}
	c.Pi.Start()
	dirs := o.Claude
	if dirs == nil {
		dirs = DefaultClaudeDirs()
	}
	status := CollectClaude(agg, dirs, c.Claude)
	for _, home := range o.CodexHomes() {
		status = append(status, CollectCodex(agg, home, c.Codex))
	}
	status = append(status, CollectCopilot(agg, o.CopilotDB))
	for _, home := range o.AntigravityHomes() {
		status = append(status, CollectAntigravity(agg, home))
	}
	if o.PiHome != "" {
		status = append(status, CollectPi(agg, o.PiHome, c.Pi))
	}
	status = append(status, CollectProxy(agg, o.ProxyLog))
	status = append(status, CollectGateway(agg, o.GatewayLog))
	if o.M365Store != "" {
		status = append(status, CollectM365(agg, o.M365Store))
	}
	if o.ReconcileFile != "" {
		status = append(status, CollectReconcile(agg, o.ReconcileFile, time.Now())...)
	}
	c.Claude.Prune()
	c.Codex.Prune()
	c.Pi.Prune()
	a, b, p := c.Claude.Stats(), c.Codex.Stats(), c.Pi.Stats()
	return status, Stats{Hits: a.Hits + b.Hits + p.Hits, Misses: a.Misses + b.Misses + p.Misses}
}

func CopilotUsed(o Options) bool {
	if o.CopilotDB == "" {
		return false
	}
	_, err := os.Stat(usage.ExpandHome(o.CopilotDB))
	return err == nil
}
