package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-usage/internal/usage"
)

var SQLitePath = "/usr/bin/sqlite3"

func querySQLiteReadOnly[T any](ctx context.Context, db, sql string) ([]T, error) {
	rows, err := queryJSON[T](ctx, sqliteURI(db, "mode=ro"), sql)
	if err == nil {
		return rows, nil
	}
	if fi, werr := os.Stat(db + "-wal"); werr == nil && fi.Size() > 0 {
		return nil, err
	}
	return queryJSON[T](ctx, sqliteURI(db, "immutable=1"), sql)
}

func queryJSON[T any](ctx context.Context, db, sql string) ([]T, error) {
	bin := SQLitePath
	if _, err := os.Stat(bin); err != nil {
		if p, lerr := exec.LookPath("sqlite3"); lerr == nil {
			bin = p
		}
	}
	cmd := exec.CommandContext(ctx, bin, "-readonly", "-json", db, sql)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	if len(bytes.TrimSpace(stdout.Bytes())) == 0 {
		return nil, nil
	}
	var rows []T
	if err := json.Unmarshal(stdout.Bytes(), &rows); err != nil {
		return nil, fmt.Errorf("decode sqlite3 output: %w", err)
	}
	return rows, nil
}

type copilotEvent struct {
	SessionID         usage.Str   `json:"session_id"`
	Model             usage.Str   `json:"model"`
	CopilotUsageModel usage.Str   `json:"copilot_usage_model"`
	InputTokens       usage.Int   `json:"input_tokens"`
	OutputTokens      usage.Int   `json:"output_tokens"`
	CacheReadTokens   usage.Int   `json:"cache_read_tokens"`
	CacheWriteTokens  usage.Int   `json:"cache_write_tokens"`
	ReasoningTokens   usage.Int   `json:"reasoning_tokens"`
	TotalNanoAIU      usage.Float `json:"total_nano_aiu"`
	CreatedAt         usage.Stamp `json:"created_at"`
	EventID           usage.Str   `json:"event_id"`
}

type copilotSession struct {
	ID         usage.Str `json:"id"`
	Cwd        usage.Str `json:"cwd"`
	Repository usage.Str `json:"repository"`
	Branch     usage.Str `json:"branch"`
	Summary    usage.Str `json:"summary"`
}

type tableColumn struct {
	Name usage.Str `json:"name"`
}

func tableColumns(ctx context.Context, db, table string) map[string]bool {
	cols := map[string]bool{}
	rows, err := querySQLiteReadOnly[tableColumn](ctx, db, "PRAGMA table_info("+table+")")
	if err != nil {
		return cols
	}
	for _, r := range rows {
		cols[strings.ToLower(string(r.Name))] = true
	}
	return cols
}

func CollectCopilot(agg *usage.Aggregator, dbPath string) Status {
	dbPath = usage.ExpandHome(dbPath)
	st := Status{Source: usage.ToolCopilot, Path: usage.Tilde(dbPath)}
	if missing := statSource(dbPath, false); missing != "" {
		st.Status = missing
		return st
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cutoffDate := "0001-01-01"
	if !agg.Cutoff.IsZero() {
		cutoffDate = agg.Cutoff.UTC().AddDate(0, 0, -1).Format("2006-01-02")
	}
	cols := tableColumns(ctx, dbPath, "assistant_usage_events")
	usageModelCol := "'' AS copilot_usage_model"
	if cols["copilot_usage_model"] {
		usageModelCol = "copilot_usage_model"
	}
	eventIDCol := "'' AS event_id"
	if cols["event_id"] {
		eventIDCol = "event_id"
	}

	inWindow := fmt.Sprintf("SELECT DISTINCT session_id FROM assistant_usage_events WHERE created_at >= '%s'", cutoffDate)
	events, err := querySQLiteReadOnly[copilotEvent](ctx, dbPath, fmt.Sprintf(
		"SELECT session_id, model, %s, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,"+
			" reasoning_tokens, total_nano_aiu, created_at, %s FROM assistant_usage_events WHERE created_at >= '%s'",
		usageModelCol, eventIDCol, cutoffDate))
	if err != nil {
		st.Status = "error: " + err.Error()
		return st
	}
	dbSessions := map[string]bool{}
	if allSess, err := querySQLiteReadOnly[struct {
		SessionID usage.Str `json:"session_id"`
	}](ctx, dbPath, "SELECT DISTINCT session_id FROM assistant_usage_events"); err == nil {
		for _, r := range allSess {
			if r.SessionID != "" {
				dbSessions[string(r.SessionID)] = true
			}
		}
	}

	seenEvents := map[string]bool{}
	for _, e := range events {
		if eid := string(e.EventID); eid != "" {
			if seenEvents[eid] {
				continue
			}
			seenEvents[eid] = true
		}
		in := int64(e.InputTokens)
		cr := int64(e.CacheReadTokens)
		cw := int64(e.CacheWriteTokens)
		out := int64(e.OutputTokens)
		reas := int64(e.ReasoningTokens)
		aiu := float64(e.TotalNanoAIU) / 1e9
		if in == 0 && (cr > 0 || cw > 0) {
			in = cr + cw
		}
		if out == 0 && reas > 0 {
			out = reas
		}
		if in == 0 && out == 0 && cr == 0 && cw == 0 && reas == 0 && aiu == 0 {
			continue
		}
		model := string(e.Model)
		if model == "" {
			model = string(e.CopilotUsageModel)
		}
		if agg.Add(usage.ToolCopilot, "github-copilot", usage.Record{
			Model: model, Time: e.CreatedAt.Time, Session: string(e.SessionID),
			Input: in, Cached: cr, CacheWrite: cw,
			Output: out, Reasoning: reas, CopilotAIU: aiu,
		}) {
			st.Requests++
		}
	}

	stateSessions := collectCopilotSessionState(agg, filepath.Join(filepath.Dir(dbPath), "session-state"), dbSessions, &st)

	sessions, err := querySQLiteReadOnly[copilotSession](ctx, dbPath,
		"SELECT id, cwd, repository, branch, summary FROM sessions WHERE id IN ("+inWindow+")")
	if err != nil {
		st.Status = "error: " + err.Error()
		return st
	}
	if len(stateSessions) > 0 {
		if allRows, err := querySQLiteReadOnly[copilotSession](ctx, dbPath,
			"SELECT id, cwd, repository, branch, summary FROM sessions"); err == nil {
			have := map[string]bool{}
			for _, s := range sessions {
				have[string(s.ID)] = true
			}
			for _, s := range allRows {
				if stateSessions[string(s.ID)] && !have[string(s.ID)] {
					sessions = append(sessions, s)
				}
			}
		}
	}

	extra := map[string]*usage.Meta{}
	metaOf := func(sid string) *usage.Meta {
		if extra[sid] == nil {
			extra[sid] = &usage.Meta{}
		}
		return extra[sid]
	}
	if turns, err := querySQLiteReadOnly[struct {
		SessionID   usage.Str `json:"session_id"`
		UserMessage usage.Str `json:"user_message"`
	}](ctx, dbPath, "SELECT session_id, user_message FROM turns WHERE session_id IN ("+inWindow+") ORDER BY session_id, turn_index"); err == nil {
		for _, t := range turns {
			m := metaOf(string(t.SessionID))
			if text := usage.CleanTitle(string(t.UserMessage), 240); text != "" && len(m.Prompts) < usage.MaxPrompts {
				m.Prompts = append(m.Prompts, text)
			}
		}
	}
	if files, err := querySQLiteReadOnly[struct {
		SessionID usage.Str `json:"session_id"`
		FilePath  usage.Str `json:"file_path"`
		ToolName  usage.Str `json:"tool_name"`
	}](ctx, dbPath, "SELECT session_id, file_path, tool_name FROM session_files WHERE session_id IN ("+inWindow+")"); err == nil {
		for _, f := range files {
			m := metaOf(string(f.SessionID))
			if f.FilePath != "" {
				m.Files.Add(usage.Tilde(string(f.FilePath)), 1)
			}
			m.Tools.Add(or(string(f.ToolName), "?"), 1)
		}
	}
	if refs, err := querySQLiteReadOnly[struct {
		SessionID usage.Str `json:"session_id"`
		RefType   usage.Str `json:"ref_type"`
		RefValue  usage.Str `json:"ref_value"`
	}](ctx, dbPath, "SELECT session_id, ref_type, ref_value FROM session_refs WHERE session_id IN ("+inWindow+")"); err == nil {
		for _, r := range refs {
			m := metaOf(string(r.SessionID))
			if ref := usage.CleanTitle(string(r.RefType)+": "+string(r.RefValue), 140); ref != "" && len(m.Refs) < usage.MaxRefs {
				m.Refs = append(m.Refs, ref)
			}
		}
	}

	for _, s := range sessions {
		k := usage.SessionKey{Tool: usage.ToolCopilot, Profile: "github-copilot", ID: string(s.ID)}
		if !agg.HasSession(k) {
			continue
		}
		m := usage.Meta{}
		if x := extra[string(s.ID)]; x != nil {
			m = *x
		}
		m.Title = usage.CleanTitle(string(s.Summary), 100)
		if m.Title != "" {
			m.TitleSrc = "summary"
		}
		m.Cwd, m.Repo, m.Branch = string(s.Cwd), string(s.Repository), string(s.Branch)
		agg.Note(k, m)
	}
	st.Status = "ok"
	return st
}

type copilotStateLine struct {
	Type      usage.Str       `json:"type"`
	ID        usage.Str       `json:"id"`
	Timestamp usage.Stamp     `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

type copilotUsageRecordData struct {
	Usage struct {
		Model            usage.Str `json:"model"`
		InputTokens      usage.Int `json:"inputTokens"`
		OutputTokens     usage.Int `json:"outputTokens"`
		CacheReadTokens  usage.Int `json:"cacheReadTokens"`
		CacheWriteTokens usage.Int `json:"cacheWriteTokens"`
		ReasoningTokens  usage.Int `json:"reasoningTokens"`
		Accounting       struct {
			UsageID usage.Str `json:"usageId"`
		} `json:"accounting"`
		CopilotUsage struct {
			TotalNanoAIU usage.Float `json:"totalNanoAiu"`
		} `json:"copilotUsage"`
	} `json:"usage"`
}

type copilotShutdownData struct {
	ModelMetrics map[string]struct {
		Usage struct {
			InputTokens      usage.Int `json:"inputTokens"`
			OutputTokens     usage.Int `json:"outputTokens"`
			CacheReadTokens  usage.Int `json:"cacheReadTokens"`
			CacheWriteTokens usage.Int `json:"cacheWriteTokens"`
			ReasoningTokens  usage.Int `json:"reasoningTokens"`
		} `json:"usage"`
		TotalNanoAIU usage.Float `json:"totalNanoAiu"`
	} `json:"modelMetrics"`
}

func collectCopilotSessionState(agg *usage.Aggregator, stateDir string, dbSessions map[string]bool, st *Status) map[string]bool {
	out := map[string]bool{}
	matches, err := filepath.Glob(filepath.Join(stateDir, "*", "events.jsonl"))
	if err != nil || len(matches) == 0 {
		return out
	}
	sort.Strings(matches)
	for _, fp := range matches {
		sid := filepath.Base(filepath.Dir(fp))
		if dbSessions[sid] {
			continue
		}
		if info, err := os.Stat(fp); err == nil && !agg.Cutoff.IsZero() && info.ModTime().Before(agg.Cutoff) {
			continue
		}
		var recs []usage.Record
		seenUsage := map[string]bool{}
		var lastShutdown *copilotShutdownData
		var lastShutdownTime time.Time
		_ = usage.EachJSONLine(fp, func(line []byte) {
			var ev copilotStateLine
			if json.Unmarshal(line, &ev) != nil {
				return
			}
			switch ev.Type {
			case "session.usage_record":
				var d copilotUsageRecordData
				if json.Unmarshal(ev.Data, &d) != nil {
					return
				}
				uid := string(d.Usage.Accounting.UsageID)
				if uid == "" {
					uid = string(ev.ID)
				}
				if uid != "" {
					if seenUsage[uid] {
						return
					}
					seenUsage[uid] = true
				}
				in := int64(d.Usage.InputTokens)
				cr := int64(d.Usage.CacheReadTokens)
				cw := int64(d.Usage.CacheWriteTokens)
				outTok := int64(d.Usage.OutputTokens)
				reas := int64(d.Usage.ReasoningTokens)
				aiu := float64(d.Usage.CopilotUsage.TotalNanoAIU) / 1e9
				if in == 0 && (cr > 0 || cw > 0) {
					in = cr + cw
				}
				if outTok == 0 && reas > 0 {
					outTok = reas
				}
				if in == 0 && outTok == 0 && cr == 0 && cw == 0 && reas == 0 && aiu == 0 {
					return
				}
				recs = append(recs, usage.Record{
					Model: string(d.Usage.Model), Time: ev.Timestamp.Time, Session: sid,
					Input: in, Cached: cr, CacheWrite: cw, Output: outTok, Reasoning: reas, CopilotAIU: aiu,
				})
			case "session.shutdown":
				var d copilotShutdownData
				if json.Unmarshal(ev.Data, &d) == nil && len(d.ModelMetrics) > 0 {
					lastShutdown = &d
					lastShutdownTime = ev.Timestamp.Time
				}
			}
		})
		if len(recs) == 0 && lastShutdown != nil {
			models := make([]string, 0, len(lastShutdown.ModelMetrics))
			for m := range lastShutdown.ModelMetrics {
				models = append(models, m)
			}
			sort.Strings(models)
			for _, m := range models {
				mv := lastShutdown.ModelMetrics[m]
				in := int64(mv.Usage.InputTokens)
				cr := int64(mv.Usage.CacheReadTokens)
				cw := int64(mv.Usage.CacheWriteTokens)
				outTok := int64(mv.Usage.OutputTokens)
				reas := int64(mv.Usage.ReasoningTokens)
				aiu := float64(mv.TotalNanoAIU) / 1e9
				if in == 0 && (cr > 0 || cw > 0) {
					in = cr + cw
				}
				if outTok == 0 && reas > 0 {
					outTok = reas
				}
				if in == 0 && outTok == 0 && cr == 0 && cw == 0 && reas == 0 && aiu == 0 {
					continue
				}
				recs = append(recs, usage.Record{
					Model: m, Time: lastShutdownTime, Session: sid,
					Input: in, Cached: cr, CacheWrite: cw, Output: outTok, Reasoning: reas, CopilotAIU: aiu,
				})
			}
		}
		for _, r := range recs {
			if agg.Add(usage.ToolCopilot, "github-copilot", r) {
				st.Requests++
				out[sid] = true
			}
		}
	}
	return out
}
