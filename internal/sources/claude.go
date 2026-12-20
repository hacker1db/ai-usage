package sources

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"ai-usage/internal/pricing"
	"ai-usage/internal/usage"
)

type ClaudeDir struct {
	Path  string
	Label string
}

var ClaudeProfiles = []ClaudeDir{
	{"~/.claude-personal", "personal"},
	{"~/.claude-subscription", "work-subscription"},
	{"~/.claude-foundry", "work-foundry"},
}

func DefaultClaudeDirs() []ClaudeDir {
	dirs := append([]ClaudeDir(nil), ClaudeProfiles...)
	retired, _ := filepath.Glob(filepath.Join(usage.Home, ".claude.retired-*"))
	sort.Strings(retired)
	for _, p := range retired {
		if isDir(filepath.Join(p, "projects")) {
			dirs = append(dirs, ClaudeDir{usage.Tilde(p), "legacy"})
		}
	}
	if isDir(filepath.Join(usage.Home, ".claude", "projects")) {
		dirs = append(dirs, ClaudeDir{"~/.claude", "no-profile"})
	}
	return dirs
}

var editTools = map[string]bool{
	"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
	"create": true, "edit": true, "apply_patch": true, "str_replace_editor": true,
}

type claudeUsage struct {
	InputTokens              usage.Int `json:"input_tokens"`
	OutputTokens             usage.Int `json:"output_tokens"`
	CacheReadInputTokens     usage.Int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens usage.Int `json:"cache_creation_input_tokens"`
	CacheCreation            struct {
		Ephemeral1h usage.Int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	OutputTokensDetails struct {
		ThinkingTokens usage.Int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

type claudeMessage struct {
	ID      usage.Str       `json:"id"`
	Model   usage.Str       `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   json.RawMessage `json:"usage"`
}

type claudeEntry struct {
	Type        usage.Str      `json:"type"`
	SessionID   usage.Str      `json:"sessionId"`
	Timestamp   usage.Stamp    `json:"timestamp"`
	AITitle     usage.Str      `json:"aiTitle"`
	Summary     usage.Str      `json:"summary"`
	CustomTitle usage.Str      `json:"customTitle"`
	Cwd         usage.Str      `json:"cwd"`
	GitBranch   usage.Str      `json:"gitBranch"`
	IsMeta      usage.Bool     `json:"isMeta"`
	IsSidechain usage.Bool     `json:"isSidechain"`
	RequestID   usage.Str      `json:"requestId"`
	Message     *claudeMessage `json:"message"`
}

type toolInput struct {
	FilePath     usage.Str `json:"file_path"`
	NotebookPath usage.Str `json:"notebook_path"`
	Description  usage.Str `json:"description"`
	Command      usage.Str `json:"command"`
}

type claudeRecord struct {
	dedupe string
	rec    usage.Record
}

type ClaudeFile struct {
	records []claudeRecord
	meta    map[string]*usage.Meta
	err     string
}

func ParseClaudeFile(path string) ClaudeFile {
	out := ClaudeFile{meta: map[string]*usage.Meta{}}
	fallback := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	metaOf := func(sid string) *usage.Meta {
		m := out.meta[sid]
		if m == nil {
			m = &usage.Meta{Slots: map[int64]struct{}{}}
			out.meta[sid] = m
		}
		return m
	}
	readErr := usage.EachJSONLine(path, func(line []byte) {
		var e claudeEntry
		if json.Unmarshal(line, &e) != nil {
			return
		}
		sid := string(e.SessionID)
		if sid == "" {
			sid = fallback
		}
		switch e.Type {
		case "ai-title", "summary", "custom-title":
			raw := e.AITitle
			if raw == "" {
				raw = e.Summary
			}
			if raw == "" {
				raw = e.CustomTitle
			}
			if t := usage.CleanTitle(string(raw), 100); t != "" {
				m := metaOf(sid)
				m.Title = t
				m.TitleSrc = string(e.Type)
				if e.Type == "ai-title" {
					m.TitleSrc = "ai"
				}
			}
			return
		case "user", "assistant":
		default:
			return
		}
		m := metaOf(sid)
		if !e.Timestamp.IsZero() {
			m.Slots[usage.Slot(e.Timestamp.Time)] = struct{}{}
		}
		if m.Cwd == "" {
			m.Cwd = string(e.Cwd)
		}
		if m.Branch == "" && e.GitBranch != "" && e.GitBranch != "HEAD" {
			m.Branch = string(e.GitBranch)
		}
		msg := e.Message
		if msg == nil {
			msg = &claudeMessage{}
		}
		if e.Type == "user" {
			if e.IsMeta || e.IsSidechain {
				return
			}
			if text := usage.CleanTitle(usage.FirstText(msg.Content), 240); text != "" {
				if m.Prompt == "" {
					m.Prompt = usage.CleanTitle(text, 100)
				}
				if len(m.Prompts) < usage.MaxPrompts {
					m.Prompts = append(m.Prompts, text)
				}
			}
			return
		}

		if msg.Content != nil {
			var items []json.RawMessage
			if json.Unmarshal(msg.Content, &items) == nil {
				for _, it := range items {
					var b struct {
						Type  usage.Str       `json:"type"`
						Name  usage.Str       `json:"name"`
						Input json.RawMessage `json:"input"`
					}
					if json.Unmarshal(it, &b) != nil || b.Type != "tool_use" {
						continue
					}
					name := string(b.Name)
					if name == "" {
						name = "?"
					}
					var in toolInput
					_ = json.Unmarshal(b.Input, &in)
					m.Tools.Add(name, 1)
					p := in.FilePath
					if p == "" {
						p = in.NotebookPath
					}
					if editTools[name] && p != "" {
						m.Files.Add(usage.Tilde(string(p)), 1)
					}
					if name == "Bash" && len(m.Commands) < usage.MaxCommands {
						c := in.Description
						if c == "" {
							c = in.Command
						}
						if cmd := usage.CleanTitle(string(c), 140); cmd != "" {
							m.Commands = append(m.Commands, cmd)
						}
					}
				}
			}
		}

		var u claudeUsage
		if raw := strings.TrimSpace(string(msg.Usage)); raw == "" || raw == "null" || raw == "{}" ||
			raw[0] != '{' || json.Unmarshal(msg.Usage, &u) != nil || msg.Model == "<synthetic>" {
			return
		}
		dedupe := ""
		if msg.ID != "" || e.RequestID != "" {
			dedupe = string(msg.ID) + "\x00" + string(e.RequestID)
		}
		cr, cw := int64(u.CacheReadInputTokens), int64(u.CacheCreationInputTokens)
		cw1h := min(int64(u.CacheCreation.Ephemeral1h), cw)
		output := int64(u.OutputTokens)
		out.records = append(out.records, claudeRecord{dedupe, usage.Record{
			Model: pricing.LongContext(string(msg.Model), int64(u.InputTokens)+cr+cw), Time: e.Timestamp.Time, Session: sid,
			Input: int64(u.InputTokens) + cr + cw, Cached: cr, CacheWrite: cw, CacheWrite1h: cw1h,
			Output: output, Reasoning: min(int64(u.OutputTokensDetails.ThinkingTokens), output),
		}})
	})
	if readErr != nil {
		out.err = usage.Tilde(path) + ": " + readErr.Error()
	}
	return out
}

type claudePending struct {
	dir int
	rec usage.Record
}

type claudeDedupe struct {
	pending []claudePending
	index   map[string]int
}

func (d *claudeDedupe) add(dir int, r claudeRecord) {
	if r.dedupe == "" {
		d.pending = append(d.pending, claudePending{dir, r.rec})
		return
	}
	i, dup := d.index[r.dedupe]
	if !dup {
		d.index[r.dedupe] = len(d.pending)
		d.pending = append(d.pending, claudePending{dir, r.rec})
		return
	}
	kept := &d.pending[i].rec
	if r.rec.Output > kept.Output {
		r.rec.Session, r.rec.Time = kept.Session, kept.Time
		*kept = r.rec
	}
}

func CollectClaude(agg *usage.Aggregator, dirs []ClaudeDir, cache *FileCache[ClaudeFile]) []Status {
	if cache == nil {
		cache = NewFileCache[ClaudeFile]()
	}
	type scanned struct {
		status Status
		label  string
		files  []parsedFile[ClaudeFile]
	}
	scans := make([]scanned, 0, len(dirs))
	dedupe := claudeDedupe{index: map[string]int{}}
	for i, d := range dirs {
		root := usage.ExpandHome(d.Path)
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = resolved
		}
		name := usage.ToolClaude + ":" + d.Label
		projects := filepath.Join(root, "projects")
		if st := statSource(projects, true); st != "" {
			scans = append(scans, scanned{status: Status{name, usage.Tilde(root), st, 0, nil}, label: d.Label})
			continue
		}
		paths, errs := jsonlFiles(projects)
		parsed, statErrs := parseAll(cache, paths, agg.Cutoff, ParseClaudeFile)
		errs = append(errs, statErrs...)
		for _, f := range parsed {
			if f.val.err != "" {
				errs = append(errs, f.val.err)
			}
			for _, r := range f.val.records {
				dedupe.add(i, r)
			}
		}
		scans = append(scans, scanned{Status{name, usage.Tilde(root), "ok", 0, capErrors(errs)}, d.Label, parsed})
	}
	for _, p := range dedupe.pending {
		if agg.Add(usage.ToolClaude, scans[p.dir].label, p.rec) {
			scans[p.dir].status.Requests++
		}
	}
	status := make([]Status, 0, len(scans))
	for _, s := range scans {
		for _, f := range s.files {
			for sid, m := range f.val.meta {
				k := usage.SessionKey{Tool: usage.ToolClaude, Profile: s.label, ID: sid}
				if agg.HasSession(k) {
					agg.Note(k, *m)
				}
			}
		}
		status = append(status, s.status)
	}
	return status
}
