package sources

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-usage/internal/usage"
)

const AntigravityProfile = "google"

const antigravityConvDir = "conversations"

type antigravityDedupe struct {
	resp map[string]struct{}
	step map[string]struct{}
}

func newAntigravityDedupe() *antigravityDedupe {
	return &antigravityDedupe{resp: map[string]struct{}{}, step: map[string]struct{}{}}
}

func CollectAntigravity(agg *usage.Aggregator, home string) Status {
	return collectAntigravityHome(agg, home, newAntigravityDedupe())
}

func CollectAntigravityHomes(agg *usage.Aggregator, homes []string) []Status {
	dedupe := newAntigravityDedupe()
	out := make([]Status, 0, len(homes))
	for _, home := range homes {
		out = append(out, collectAntigravityHome(agg, home, dedupe))
	}
	return out
}

func collectAntigravityHome(agg *usage.Aggregator, home string, dedupe *antigravityDedupe) Status {
	home = usage.ExpandHome(home)
	st := Status{Source: usage.ToolAntigravity, Path: usage.Tilde(home)}
	convDir := filepath.Join(home, antigravityConvDir)
	if missing := statSource(convDir, true); missing != "" {
		st.Status = missing
		return st
	}
	dbs, err := filepath.Glob(filepath.Join(convDir, "*.db"))
	if err != nil {
		st.Status = "error: " + err.Error()
		return st
	}
	sort.Strings(dbs)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var errs []string
	seen := map[string]bool{}
	for _, db := range dbs {
		if newest(db).Before(agg.Cutoff) {
			continue
		}
		id := strings.TrimSuffix(filepath.Base(db), ".db")
		recs, err := readAntigravityConversation(ctx, db, id, dedupe)
		if err != nil {
			errs = append(errs, usage.Tilde(db)+": "+err.Error())
			continue
		}
		for _, r := range recs {
			r.Session = id
			if agg.Add(usage.ToolAntigravity, AntigravityProfile, r) {
				st.Requests++
				seen[id] = true
			}
		}
	}
	if len(seen) > 0 {
		noteAntigravitySessions(ctx, agg, home, seen)
	}
	st.Status = "ok"
	st.Errors = capErrors(errs)
	return st
}

func newest(db string) time.Time {
	var t time.Time
	for _, p := range []string{db, db + "-wal"} {
		if info, err := os.Stat(p); err == nil && info.ModTime().After(t) {
			t = info.ModTime()
		}
	}
	return t
}

func queryAntigravity[T any](ctx context.Context, db, sql string) ([]T, error) {
	return querySQLiteReadOnly[T](ctx, db, sql)
}

func sqliteURI(path, query string) string {
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String()
}

func readAntigravityConversation(ctx context.Context, db, convID string, dedupe *antigravityDedupe) ([]usage.Record, error) {
	type stepRow struct {
		Idx  usage.Int `json:"i"`
		Data usage.Str `json:"d"`
	}
	type hexRow struct {
		Data usage.Str `json:"d"`
	}
	steps, err := queryAntigravity[stepRow](ctx, db, "SELECT idx AS i, hex(metadata) AS d FROM steps WHERE metadata IS NOT NULL ORDER BY idx")
	if err != nil {
		return nil, err
	}

	names := map[uint64]string{}
	if gens, err := queryAntigravity[hexRow](ctx, db, "SELECT hex(data) AS d FROM gen_metadata ORDER BY idx"); err == nil {
		for _, g := range gens {
			if b, err := hex.DecodeString(string(g.Data)); err == nil {
				if enum, name := antigravityModelName(b); enum != 0 && name != "" {
					names[enum] = name
				}
			}
		}
	}
	var out []usage.Record
	for _, s := range steps {
		b, err := hex.DecodeString(string(s.Data))
		if err != nil {
			continue
		}
		r, enum, respID, ok := parseAntigravityStep(b)
		if !ok {
			continue
		}
		if dedupe != nil {
			stepKey := fmt.Sprintf("%s|%d", convID, int64(s.Idx))
			if _, dup := dedupe.step[stepKey]; dup {
				continue
			}
			if respID != "" {
				if _, dup := dedupe.resp[respID]; dup {
					continue
				}
				dedupe.resp[respID] = struct{}{}
			}
			dedupe.step[stepKey] = struct{}{}
		}
		r.Model = names[enum]
		if r.Model == "" {
			r.Model = fmt.Sprintf("antigravity-model-%d", enum)
		}
		out = append(out, r)
	}
	return out, nil
}

const (
	agStepCreated = 1
	agStepUsage   = 9
	agStepModel   = 11

	agUsageModel      = 1
	agUsageInput      = 2
	agUsageOutput     = 3
	agUsageCacheWrite = 4
	agUsageCacheRead  = 5
	agUsageRespID     = 7
	agUsageThinking   = 9

	agGenInfo      = 1
	agGenInfoModel = 3
	agGenInfoName  = 19
)

func antigravityStepUsage(b []byte) (r usage.Record, enum uint64, ok bool) {
	r, enum, _, ok = parseAntigravityStep(b)
	return r, enum, ok
}

func parseAntigravityStep(b []byte) (r usage.Record, enum uint64, respID string, ok bool) {
	var created, stats []byte
	var stepModel uint64
	err := pbEach(b, func(f int, v uint64, sub []byte) {
		switch f {
		case agStepCreated:
			created = sub
		case agStepUsage:
			stats = sub
		case agStepModel:
			stepModel = v
		}
	})
	if err != nil || stats == nil || created == nil {
		return r, 0, "", false
	}
	var sec, nanos uint64
	_ = pbEach(created, func(f int, v uint64, _ []byte) {
		switch f {
		case 1:
			sec = v
		case 2:
			nanos = v
		}
	})
	var in, out, cw, cr, think uint64
	if pbEach(stats, func(f int, v uint64, sub []byte) {
		switch f {
		case agUsageModel:
			enum = v
		case agUsageInput:
			in = v
		case agUsageOutput:
			out = v
		case agUsageCacheWrite:
			cw = v
		case agUsageCacheRead:
			cr = v
		case agUsageRespID:
			if sub != nil {
				respID = string(sub)
			}
		case agUsageThinking:
			think = v
		}
	}) != nil || sec == 0 || in+out+cw+cr+think == 0 {
		return r, 0, "", false
	}
	if enum == 0 {
		enum = stepModel
	}
	if out == 0 && think > 0 {
		out = think
	}
	r = usage.Record{
		Time:  time.Unix(int64(sec), int64(nanos)).UTC(),                     //nolint:gosec // G115: protobuf timestamps fit int64
		Input: int64(in + cr + cw), Cached: int64(cr), CacheWrite: int64(cw), //nolint:gosec // G115: token counts
		Output: int64(out), Reasoning: int64(think), //nolint:gosec // G115: token counts
	}
	return r, enum, respID, true
}

func antigravityModelName(b []byte) (enum uint64, name string) {
	_ = pbEach(b, func(f int, _ uint64, sub []byte) {
		if f != agGenInfo || sub == nil {
			return
		}
		_ = pbEach(sub, func(f int, v uint64, s []byte) {
			switch f {
			case agGenInfoModel:
				enum = v
			case agGenInfoName:
				name = string(s)
			}
		})
	})
	return enum, name
}

var errPB = errors.New("malformed protobuf")

func pbEach(b []byte, fn func(field int, v uint64, sub []byte)) error {
	for len(b) > 0 {
		key, n := pbVarint(b)
		if n == 0 {
			return errPB
		}
		b = b[n:]
		field, wire := int(key>>3), key&7 //nolint:gosec // G115: field numbers fit int
		if field == 0 {
			return errPB
		}
		switch wire {
		case 0:
			v, n := pbVarint(b)
			if n == 0 {
				return errPB
			}
			b = b[n:]
			fn(field, v, nil)
		case 1:
			if len(b) < 8 {
				return errPB
			}
			b = b[8:]
		case 2:
			l, n := pbVarint(b)
			if n == 0 || l > uint64(len(b)-n) { //nolint:gosec // G115: len is non-negative
				return errPB
			}
			sub := b[n : n+int(l)] //nolint:gosec // G115: bounded by len(b) above
			b = b[n+int(l):]       //nolint:gosec // G115: bounded by len(b) above
			fn(field, 0, sub)
		case 5:
			if len(b) < 4 {
				return errPB
			}
			b = b[4:]
		default:
			return errPB
		}
	}
	return nil
}

func pbVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func noteAntigravitySessions(ctx context.Context, agg *usage.Aggregator, home string, ids map[string]bool) {
	meta := map[string]*usage.Meta{}
	metaOf := func(id string) *usage.Meta {
		if meta[id] == nil {
			meta[id] = &usage.Meta{}
		}
		return meta[id]
	}
	summaries := filepath.Join(home, "conversation_summaries.db")
	if _, err := os.Stat(summaries); err == nil {
		rows, err := queryAntigravity[struct {
			ID         usage.Str `json:"conversation_id"`
			Title      usage.Str `json:"title"`
			Workspaces usage.Str `json:"workspace_uris"`
		}](ctx, summaries, "SELECT conversation_id, title, workspace_uris FROM conversation_summaries")
		if err == nil {
			for _, r := range rows {
				id := string(r.ID)
				if !ids[id] {
					continue
				}
				m := metaOf(id)
				if t := usage.CleanTitle(string(r.Title), 100); t != "" {
					m.Title, m.TitleSrc = t, "summary"
				}
				var uris []string
				if json.Unmarshal([]byte(r.Workspaces), &uris) == nil && len(uris) > 0 {
					if u, err := url.Parse(uris[0]); err == nil && u.Scheme == "file" {
						m.Cwd = u.Path
					}
				}
			}
		}
	}
	if f, err := os.Open(filepath.Join(home, "history.jsonl")); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var h struct {
				Display        string `json:"display"`
				Type           string `json:"type"`
				ConversationID string `json:"conversationId"`
				Workspace      string `json:"workspace"`
			}
			if json.Unmarshal(sc.Bytes(), &h) != nil || !ids[h.ConversationID] || h.Type == "slash_command" {
				continue
			}
			m := metaOf(h.ConversationID)
			text := usage.CleanTitle(h.Display, 240)
			if text != "" && m.Prompt == "" {
				m.Prompt = usage.CleanTitle(h.Display, 100)
			}
			if text != "" && len(m.Prompts) < usage.MaxPrompts {
				m.Prompts = append(m.Prompts, text)
			}
			if m.Cwd == "" {
				m.Cwd = h.Workspace
			}
		}
		_ = f.Close()
	}
	for id, m := range meta {
		k := usage.SessionKey{Tool: usage.ToolAntigravity, Profile: AntigravityProfile, ID: id}
		if !agg.HasSession(k) {
			continue
		}
		agg.Note(k, *m)
	}
}
