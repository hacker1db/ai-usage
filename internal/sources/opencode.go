package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-usage/internal/usage"
)

type openCodeTokens struct {
	Total     usage.Int `json:"total"`
	Input     usage.Int `json:"input"`
	Output    usage.Int `json:"output"`
	Reasoning usage.Int `json:"reasoning"`
	Cache     struct {
		Read  usage.Int `json:"read"`
		Write usage.Int `json:"write"`
	} `json:"cache"`
}

type openCodeV1Data struct {
	Role       usage.Str      `json:"role"`
	ProviderID usage.Str      `json:"providerID"`
	ModelID    usage.Str      `json:"modelID"`
	Tokens     openCodeTokens `json:"tokens"`
	Time       struct {
		Created usage.Int `json:"created"`
	} `json:"time"`
}

type openCodeV2Data struct {
	Model struct {
		ProviderID usage.Str `json:"providerID"`
		ID         usage.Str `json:"id"`
	} `json:"model"`
	Tokens openCodeTokens `json:"tokens"`
	Time   struct {
		Created usage.Int `json:"created"`
	} `json:"time"`
}

type openCodeSessionMeta struct {
	ID        usage.Str `json:"id"`
	Directory usage.Str `json:"directory"`
	Title     usage.Str `json:"title"`
	Version   usage.Str `json:"version"`
}

type openCodeMsgRow struct {
	ID          usage.Str `json:"id"`
	SessionID   usage.Str `json:"session_id"`
	TimeCreated usage.Int `json:"time_created"`
	Data        usage.Str `json:"data"`
}

func openCodeNormalize(tok openCodeTokens, sessVersion string, v2 bool) (in, cr, cw, out, reas int64, ok bool) {
	rawIn := int64(tok.Input)
	rawOut := int64(tok.Output)
	reas = int64(tok.Reasoning)
	cr = int64(tok.Cache.Read)
	cw = int64(tok.Cache.Write)
	tot := int64(tok.Total)
	if rawIn+rawOut+reas+cr+cw == 0 {
		return 0, 0, 0, 0, 0, false
	}
	switch {
	case v2:
		in = rawIn + cr + cw
	case tot > 0 && tot == rawIn+rawOut+reas+cr+cw:
		in = rawIn + cr + cw
	case strings.HasPrefix(sessVersion, "0."):
		in = max(rawIn, cr+cw)
	default:
		in = rawIn + cr + cw
	}
	out = rawOut + reas
	return in, cr, cw, out, reas, true
}

func openCodeTime(createdMs, rowMs int64) time.Time {
	ms := createdMs
	if ms == 0 {
		ms = rowMs
	}
	if ms == 0 {
		return time.Time{}
	}
	if ms < 1e12 {
		return time.Unix(ms, 0).UTC()
	}
	return time.UnixMilli(ms).UTC()
}

func sqliteTables(ctx context.Context, db string) (map[string]bool, error) {
	rows, err := querySQLiteReadOnly[struct {
		Name usage.Str `json:"name"`
	}](ctx, db, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		out[string(r.Name)] = true
	}
	return out, nil
}

func CollectOpenCode(agg *usage.Aggregator, home string) Status {
	root := usage.ExpandHome(home)
	st := Status{Source: usage.ToolOpenCode, Path: usage.Tilde(root)}
	if missing := statSource(root, false); missing != "" {
		st.Status = missing
		return st
	}
	dbPath := root
	if isDir(root) {
		dbPath = filepath.Join(root, "opencode.db")
		if _, err := os.Stat(dbPath); err != nil {
			storageDir := filepath.Join(root, "storage", "message")
			if isDir(storageDir) {
				return collectOpenCodeStorage(agg, root, storageDir)
			}
			st.Status = "not found"
			return st
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	tables, err := sqliteTables(ctx, dbPath)
	if err != nil {
		st.Status = "error: " + err.Error()
		return st
	}

	sessMeta := map[string]openCodeSessionMeta{}
	for _, tbl := range []string{"session", "session_v2"} {
		if !tables[tbl] {
			continue
		}
		if rows, err := querySQLiteReadOnly[openCodeSessionMeta](ctx, dbPath,
			"SELECT id, directory, COALESCE(title, '') AS title, COALESCE(version, '') AS version FROM "+tbl); err == nil {
			for _, r := range rows {
				id := string(r.ID)
				if _, ok := sessMeta[id]; !ok {
					sessMeta[id] = r
				}
			}
		}
	}

	var cutoffMs int64
	if !agg.Cutoff.IsZero() {
		cutoffMs = agg.Cutoff.AddDate(0, 0, -1).UnixMilli()
	}

	seen := map[string]bool{}
	noted := map[usage.SessionKey]bool{}
	record := func(mid, sid, prof, mod string, ts time.Time, in, cr, cw, out, reas int64) {
		if mid != "" {
			if seen[mid] {
				return
			}
			seen[mid] = true
		}
		if prof == "" {
			prof = "unknown"
		}
		if agg.Add(usage.ToolOpenCode, prof, usage.Record{
			Model: mod, Time: ts, Session: sid,
			Input: in, Cached: cr, CacheWrite: cw, Output: out, Reasoning: reas,
		}) {
			st.Requests++
			if sid != "" {
				noted[usage.SessionKey{Tool: usage.ToolOpenCode, Profile: prof, ID: sid}] = true
			}
		}
	}

	if tables["message"] {
		q := fmt.Sprintf("SELECT id, session_id, time_created, data FROM message WHERE json_extract(data,'$.role')='assistant' AND time_created >= %d", cutoffMs)
		rows, err := querySQLiteReadOnly[openCodeMsgRow](ctx, dbPath, q)
		if err != nil {
			st.Status = "error: " + err.Error()
			return st
		}
		for _, r := range rows {
			var d openCodeV1Data
			if json.Unmarshal([]byte(r.Data), &d) != nil {
				continue
			}
			sid := string(r.SessionID)
			ver := string(sessMeta[sid].Version)
			in, cr, cw, out, reas, ok := openCodeNormalize(d.Tokens, ver, false)
			if !ok {
				continue
			}
			ts := openCodeTime(int64(d.Time.Created), int64(r.TimeCreated))
			record(string(r.ID), sid, string(d.ProviderID), string(d.ModelID), ts, in, cr, cw, out, reas)
		}
	}

	if tables["session_message"] {
		q := fmt.Sprintf("SELECT id, session_id, time_created, data FROM session_message WHERE type='assistant' AND time_created >= %d", cutoffMs)
		rows, err := querySQLiteReadOnly[openCodeMsgRow](ctx, dbPath, q)
		if err != nil {
			st.Status = "error: " + err.Error()
			return st
		}
		for _, r := range rows {
			var d openCodeV2Data
			if json.Unmarshal([]byte(r.Data), &d) != nil {
				continue
			}
			in, cr, cw, out, reas, ok := openCodeNormalize(d.Tokens, "", true)
			if !ok {
				continue
			}
			ts := openCodeTime(int64(d.Time.Created), int64(r.TimeCreated))
			record(string(r.ID), string(r.SessionID), string(d.Model.ProviderID), string(d.Model.ID), ts, in, cr, cw, out, reas)
		}
	}

	for k := range noted {
		sm, ok := sessMeta[k.ID]
		if !ok {
			continue
		}
		m := usage.Meta{Cwd: string(sm.Directory)}
		if t := usage.CleanTitle(string(sm.Title), 100); t != "" {
			m.Title = t
			m.TitleSrc = "session"
		}
		agg.Note(k, m)
	}
	st.Status = "ok"
	return st
}

func collectOpenCodeStorage(agg *usage.Aggregator, root, msgDir string) Status {
	st := Status{Source: usage.ToolOpenCode, Path: usage.Tilde(root)}
	var files []string
	var errs []string
	_ = filepath.WalkDir(msgDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, usage.Tilde(p)+": "+err.Error())
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	seen := map[string]bool{}
	for _, fp := range files {
		if info, err := os.Stat(fp); err == nil && !agg.Cutoff.IsZero() && info.ModTime().Before(agg.Cutoff) {
			continue
		}
		b, err := os.ReadFile(fp)
		if err != nil {
			errs = append(errs, usage.Tilde(fp)+": "+err.Error())
			continue
		}
		var d struct {
			ID        usage.Str `json:"id"`
			SessionID usage.Str `json:"sessionID"`
			openCodeV1Data
		}
		if json.Unmarshal(b, &d) != nil || d.Role != "assistant" {
			continue
		}
		mid := string(d.ID)
		if mid != "" {
			if seen[mid] {
				continue
			}
			seen[mid] = true
		}
		in, cr, cw, out, reas, ok := openCodeNormalize(d.Tokens, "", false)
		if !ok {
			continue
		}
		prof := string(d.ProviderID)
		if prof == "" {
			prof = "unknown"
		}
		ts := openCodeTime(int64(d.Time.Created), 0)
		if agg.Add(usage.ToolOpenCode, prof, usage.Record{
			Model: string(d.ModelID), Time: ts, Session: string(d.SessionID),
			Input: in, Cached: cr, CacheWrite: cw, Output: out, Reasoning: reas,
		}) {
			st.Requests++
		}
	}
	st.Status = "ok"
	st.Errors = capErrors(errs)
	return st
}
