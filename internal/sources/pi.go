package sources

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"ai-usage/internal/usage"
)

type piUsage struct {
	Input       usage.Int `json:"input"`
	Output      usage.Int `json:"output"`
	CacheRead   usage.Int `json:"cacheRead"`
	CacheWrite  usage.Int `json:"cacheWrite"`
	Reasoning   usage.Int `json:"reasoning"`
	TotalTokens usage.Int `json:"totalTokens"`
}

type piMessage struct {
	Role       usage.Str       `json:"role"`
	Provider   usage.Str       `json:"provider"`
	Model      usage.Str       `json:"model"`
	StopReason usage.Str       `json:"stopReason"`
	Timestamp  usage.Int       `json:"timestamp"`
	Content    json.RawMessage `json:"content"`
	Usage      json.RawMessage `json:"usage"`
}

type piEntry struct {
	Type          usage.Str   `json:"type"`
	ID            usage.Str   `json:"id"`
	Timestamp     usage.Stamp `json:"timestamp"`
	Cwd           usage.Str   `json:"cwd"`
	ParentSession usage.Str   `json:"parentSession"`
	Name          usage.Str   `json:"name"`
	Provider      usage.Str   `json:"provider"`
	ModelID       usage.Str   `json:"modelId"`
	Message       *piMessage  `json:"message"`
}

type piToolArgs struct {
	Path     usage.Str `json:"path"`
	FilePath usage.Str `json:"file_path"`
	Command  usage.Str `json:"command"`
}

type piRecord struct {
	profile string
	rec     usage.Record
}

type PiFile struct {
	sid     string
	records []piRecord
	meta    *usage.Meta
	err     string
}

func ParsePiFile(path string) PiFile {
	sid := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if _, after, ok := strings.Cut(sid, "_"); ok && after != "" {
		sid = after
	}
	meta := &usage.Meta{Slots: map[int64]struct{}{}}
	out := PiFile{sid: sid, meta: meta}
	curProvider := ""
	curModel := ""
	var forkCutoff time.Time
	seenIDs := map[string]struct{}{}

	readErr := usage.EachJSONLine(path, func(line []byte) {
		var e piEntry
		if json.Unmarshal(line, &e) != nil {
			return
		}
		switch e.Type {
		case "session":
			if e.ID != "" {
				out.sid = string(e.ID)
			}
			if meta.Cwd == "" && e.Cwd != "" {
				meta.Cwd = string(e.Cwd)
			}
			if e.ParentSession != "" && !e.Timestamp.IsZero() {
				forkCutoff = e.Timestamp.Time
			}
			return
		case "session_info":
			if t := usage.CleanTitle(string(e.Name), 100); t != "" {
				meta.Title = t
				meta.TitleSrc = "session"
			}
			return
		case "model_change":
			if e.Provider != "" {
				curProvider = string(e.Provider)
			}
			if e.ModelID != "" {
				curModel = string(e.ModelID)
			}
			return
		case "message":
		default:
			return
		}

		msg := e.Message
		if msg == nil {
			return
		}
		if e.ID != "" {
			if _, dup := seenIDs[string(e.ID)]; dup {
				return
			}
			seenIDs[string(e.ID)] = struct{}{}
		}
		ts := e.Timestamp.Time
		if ts.IsZero() && msg.Timestamp > 0 {
			ts = time.UnixMilli(int64(msg.Timestamp)).UTC()
		}
		if !forkCutoff.IsZero() && !ts.IsZero() && ts.Before(forkCutoff) {
			return
		}
		if !ts.IsZero() {
			meta.Slots[usage.Slot(ts)] = struct{}{}
		}

		switch msg.Role {
		case "user":
			if text := usage.CleanTitle(usage.FirstText(msg.Content), 240); text != "" {
				if meta.Prompt == "" {
					meta.Prompt = usage.CleanTitle(text, 100)
				}
				if len(meta.Prompts) < usage.MaxPrompts {
					meta.Prompts = append(meta.Prompts, text)
				}
			}
			return
		case "assistant":
		default:
			return
		}

		if msg.Content != nil {
			var items []json.RawMessage
			if json.Unmarshal(msg.Content, &items) == nil {
				for _, it := range items {
					var b struct {
						Type      usage.Str       `json:"type"`
						Name      usage.Str       `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					}
					if json.Unmarshal(it, &b) != nil || b.Type != "toolCall" {
						continue
					}
					name := string(b.Name)
					if name == "" {
						name = "?"
					}
					var args piToolArgs
					_ = json.Unmarshal(b.Arguments, &args)
					meta.Tools.Add(name, 1)
					p := args.Path
					if p == "" {
						p = args.FilePath
					}
					if (editTools[name] || name == "write") && p != "" {
						meta.Files.Add(usage.Tilde(string(p)), 1)
					}
					if strings.EqualFold(name, "bash") && len(meta.Commands) < usage.MaxCommands {
						if cmd := usage.CleanTitle(string(args.Command), 140); cmd != "" {
							meta.Commands = append(meta.Commands, cmd)
						}
					}
				}
			}
		}

		var u piUsage
		if raw := strings.TrimSpace(string(msg.Usage)); raw == "" || raw == "null" || raw == "{}" ||
			raw[0] != '{' || json.Unmarshal(msg.Usage, &u) != nil {
			return
		}
		cr, cw := int64(u.CacheRead), int64(u.CacheWrite)
		in := int64(u.Input) + cr + cw
		outTok := int64(u.Output)
		reas := int64(u.Reasoning)
		if outTok == 0 && reas > 0 {
			outTok = reas
		}
		if in == 0 && outTok == 0 {
			return
		}
		provider := string(msg.Provider)
		if provider == "" {
			provider = curProvider
		}
		if provider == "" {
			provider = "unknown"
		}
		model := string(msg.Model)
		if model == "" {
			model = curModel
		}
		out.records = append(out.records, piRecord{
			profile: provider,
			rec: usage.Record{
				Model: model, Time: ts, Session: out.sid,
				Input: in, Cached: cr, CacheWrite: cw, Output: outTok, Reasoning: reas,
			},
		})
	})
	if readErr != nil {
		out.err = usage.Tilde(path) + ": " + readErr.Error()
	}
	return out
}

func CollectPi(agg *usage.Aggregator, home string, cache *FileCache[PiFile]) Status {
	if cache == nil {
		cache = NewFileCache[PiFile]()
	}
	root := usage.ExpandHome(home)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	sessions := filepath.Join(root, "sessions")
	if st := statSource(sessions, true); st != "" {
		return Status{usage.ToolPi, usage.Tilde(root), st, 0, nil}
	}
	count := 0
	paths, errs := jsonlFiles(sessions)
	parsed, statErrs := parseAll(cache, paths, agg.Cutoff, ParsePiFile)
	errs = append(errs, statErrs...)
	for _, f := range parsed {
		if f.val.err != "" {
			errs = append(errs, f.val.err)
		}
		profiles := map[string]struct{}{}
		for _, r := range f.val.records {
			if agg.Add(usage.ToolPi, r.profile, r.rec) {
				count++
				profiles[r.profile] = struct{}{}
			}
		}
		if f.val.meta != nil {
			for prof := range profiles {
				k := usage.SessionKey{Tool: usage.ToolPi, Profile: prof, ID: f.val.sid}
				if agg.HasSession(k) {
					agg.Note(k, *f.val.meta)
				}
			}
		}
	}
	return Status{usage.ToolPi, usage.Tilde(root), "ok", count, capErrors(errs)}
}
