package accuracy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-usage/internal/sources"
	"ai-usage/internal/usage"
)

type event struct {
	source, profile, model, tier string
	at                           time.Time
	usage.Metrics
	credits *float64
}

type ledger struct {
	events    map[string]event
	anonymous int
	files     map[string]fs.FileInfo
}

func (l *ledger) put(id string, e event) {
	if id == "" {
		l.anonymous++
		id = fmt.Sprintf("\x00%d", l.anonymous)
	}
	key := e.source + "\x00" + id
	if e.model == "" {
		e.model = "unknown"
	}
	if e.Requests == 0 {
		e.Requests = 1
	}
	e.Total = e.Input + e.Output
	if old, ok := l.events[key]; ok {
		if e.Total < old.Total || e.Total == old.Total && e.Reasoning <= old.Reasoning {
			return
		}
		e.at = old.at
	}
	l.events[key] = e
}

func truth(o sources.Options) (*ledger, error) {
	l := &ledger{events: map[string]event{}, files: map[string]fs.FileInfo{}}
	type job struct {
		source, path string
		read         func(string) error
	}
	var jobs []job
	for _, d := range o.Claude {
		jobs = append(jobs, job{usage.ToolClaude, d.Path, func(p string) error {
			return l.walk(p, "projects", ".jsonl", func(file string) error { return l.messages(file, d.Label, false) })
		}})
	}
	for _, h := range o.CodexHomes() {
		jobs = append(jobs, job{usage.ToolCodex, h, func(p string) error {
			for _, dir := range []string{"sessions", "archived_sessions"} {
				if err := l.walk(p, dir, ".jsonl", l.codex); err != nil {
					return err
				}
			}
			return nil
		}})
	}
	for _, h := range o.AntigravityHomes() {
		jobs = append(jobs, job{usage.ToolAntigravity, h, func(p string) error { return l.walk(p, "conversations", ".db", l.antigravity) }})
	}
	jobs = append(jobs, job{usage.ToolPi, o.PiHome, func(p string) error {
		return l.walk(p, "sessions", ".jsonl", func(file string) error { return l.messages(file, "", true) })
	}},
		job{usage.ToolCopilot, o.CopilotDB, l.copilot},
		job{usage.ToolM365, o.M365Store, l.m365},
		job{usage.ToolGateway, o.GatewayLog, func(p string) error { return l.proxy(p, true) }},
		job{usage.ToolProxy, o.ProxyLog, func(p string) error { return l.proxy(p, false) }})
	for _, j := range jobs {
		if j.path == "" {
			continue
		}
		p, err := filepath.EvalSymlinks(usage.ExpandHome(j.path))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			if info, statErr := os.Stat(p); statErr == nil && info.Mode().IsRegular() {
				l.files[p] = info
			}
			err = j.read(p)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: cannot read or decode truth data (%T)", j.source, err)
		}
	}
	return l, nil
}

func (l *ledger) unchanged() bool {
	for path, before := range l.files {
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) || after.Size() < before.Size() || after.Size() == before.Size() && !after.ModTime().Equal(before.ModTime()) {
			return false
		}
	}
	return true
}

func (l *ledger) walk(root, dir, ext string, read func(string) error) error {
	p := filepath.Join(root, dir)
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && filepath.Ext(path) == ext {
			info, err := d.Info()
			if err != nil {
				return err
			}
			l.files[path] = info
			return read(path)
		}
		return nil
	})
}

func lines[T any](path string, visit func(T)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		b, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(bytes.TrimSpace(b)) != 0 {
			var v T
			if decodeErr := json.Unmarshal(b, &v); decodeErr != nil {
				if errors.Is(err, io.EOF) && !json.Valid(b) {
					return nil
				}
				return decodeErr
			}
			visit(v)
		}
		if err != nil {
			return nil
		}
	}
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

type assistantUsage struct {
	Input, Output, CacheRead, CacheWrite, Reasoning int64
	InputTokens                                     int64 `json:"input_tokens"`
	OutputTokens                                    int64 `json:"output_tokens"`
	Read                                            int64 `json:"cache_read_input_tokens"`
	Write                                           int64 `json:"cache_creation_input_tokens"`
	Creation                                        struct {
		Short int64 `json:"ephemeral_5m_input_tokens"`
		Long  int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	Details struct {
		Thinking int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	Speed string
	Tier  string `json:"service_tier"`
}

type messageLine struct {
	Type, ID, RequestID, Provider, ModelID string
	Timestamp                              time.Time
	Message                                *struct {
		Role, ID, ResponseID, Model, Provider string
		Timestamp                             int64
		Usage                                 *assistantUsage
	}
}

func (l *ledger) messages(path, label string, pi bool) error {
	var provider, model string
	return lines(path, func(r messageLine) {
		if pi && r.Type == "model_change" {
			provider = first(r.Provider, provider)
			model = first(r.ModelID, model)
		}
		m := r.Message
		if m == nil || m.Usage == nil || m.Model == "<synthetic>" {
			return
		}
		u := m.Usage
		if pi {
			if r.Type != "message" || m.Role != "assistant" || u.Input+u.Output+u.CacheRead+u.CacheWrite == 0 {
				return
			}
			if r.Timestamp.IsZero() && m.Timestamp > 0 {
				r.Timestamp = time.UnixMilli(m.Timestamp)
			}
			l.put(first(m.ResponseID, m.ID, r.ID), event{source: usage.ToolPi, profile: first(m.Provider, provider, "unknown"), model: first(m.Model, model), at: r.Timestamp,
				Metrics: usage.Metrics{Input: u.Input + u.CacheRead + u.CacheWrite, Cached: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output, Reasoning: u.Reasoning}})
		} else if r.Type == "assistant" {
			write := max(u.Write, u.Creation.Short+u.Creation.Long)
			l.put(first(m.ID, r.RequestID), event{source: usage.ToolClaude, profile: label, model: m.Model, at: r.Timestamp, tier: first(u.Speed, u.Tier),
				Metrics: usage.Metrics{Input: u.InputTokens + u.Read + write, Cached: u.Read, CacheWrite: write, CacheWrite1h: u.Creation.Long, Output: u.OutputTokens, Reasoning: u.Details.Thinking}})
		}
	})
}

func (l *ledger) proxy(path string, gateway bool) error {
	type request struct {
		Time                         time.Time
		Msg, Model, Provider, Client string
		Status                       int
		Upstream                     string `json:"upstream_model"`
		Request                      string `json:"request_id"`
		Response                     string `json:"response_id"`
		Tier                         string `json:"service_tier"`
		Input                        int64  `json:"input_tokens"`
		Cached                       int64  `json:"cached_tokens"`
		Write                        int64  `json:"cache_write_tokens"`
		Output                       int64  `json:"output_tokens"`
		Reasoning                    int64  `json:"reasoning_tokens"`
	}
	return lines(path, func(r request) {
		if r.Msg != "request" || (r.Status != 0 && r.Status/100 != 2) {
			return
		}
		e := event{source: usage.ToolProxy, profile: first(r.Client, "unknown"), model: r.Model, at: r.Time, tier: r.Tier,
			Metrics: usage.Metrics{Input: r.Input, Cached: r.Cached, CacheWrite: r.Write, Output: r.Output, Reasoning: r.Reasoning}}
		if gateway {
			if r.Provider == "" || r.Status == 0 {
				return
			}
			e.source, e.profile, e.model = usage.ToolGateway, r.Provider, first(r.Upstream, r.Model)
		}
		l.put(first(r.Response, r.Request), e)
	})
}

func (l *ledger) m365(path string) error {
	var store struct {
		Days map[string]struct {
			Date    string `json:"reportSelectedDate"`
			Actions int64  `json:"allAppsCopilotActionCount"`
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &store); err != nil {
		return err
	}
	for _, d := range store.Days {
		if d.Actions <= 0 {
			continue
		}
		at, err := time.ParseInLocation(time.DateOnly, d.Date, time.Local)
		if err != nil {
			return err
		}
		l.put(d.Date, event{source: usage.ToolM365, profile: "work-m365", model: "m365-copilot", at: at, Metrics: usage.Metrics{Requests: d.Actions}})
	}
	return nil
}

func parseUTC(s string) time.Time {
	s = strings.Replace(s, " ", "T", 1)
	if len(s) == 19 || len(s) > 19 && !strings.ContainsAny(s[19:], "Z+-") {
		s += "Z"
	}
	v, _ := time.Parse(time.RFC3339Nano, s)
	return v
}
