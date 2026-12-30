package accuracy

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"ai-usage/internal/usage"
)

func query[T any](db, sql string) ([]T, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run := func(mode string) ([]byte, error) {
		uri := (&url.URL{Scheme: "file", Path: db, RawQuery: mode}).String()
		return exec.CommandContext(ctx, "/usr/bin/sqlite3", "-readonly", "-json", uri, sql).Output()
	}
	var err error
	db, err = filepath.Abs(db)
	if err != nil {
		return nil, err
	}
	b, err := run("mode=ro")
	if err != nil {
		if st, statErr := os.Stat(db + "-wal"); errors.Is(statErr, os.ErrNotExist) || statErr == nil && st.Size() == 0 {
			b, err = run("immutable=1")
		}
	}
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return nil, err
	}
	var rows []T
	err = json.Unmarshal(b, &rows)
	return rows, err
}

func (l *ledger) copilot(path string) error {
	type row struct {
		ID, Session, Model, Stamp                 string
		Fresh, Read, Written, Generated, Thinking int64
		Nano                                      *float64
	}
	cols, err := query[struct{ Name string }](path, "PRAGMA table_info(assistant_usage_events)")
	if err != nil {
		return err
	}
	id := "CAST(rowid AS TEXT)"
	for _, c := range cols {
		if c.Name == "event_id" {
			id = "COALESCE(NULLIF(event_id,''),CAST(rowid AS TEXT))"
		}
	}
	rows, err := query[row](path, "SELECT "+id+" AS id, session_id AS session, model, created_at AS stamp, input_tokens AS fresh, cache_read_tokens AS read, cache_write_tokens AS written, output_tokens AS generated, reasoning_tokens AS thinking, total_nano_aiu AS nano FROM assistant_usage_events")
	if err != nil {
		return err
	}
	for _, r := range rows {
		at := parseUTC(r.Stamp)
		if at.IsZero() {
			return errors.New("invalid copilot date")
		}
		if r.Nano != nil {
			*r.Nano /= 1e9
		}
		l.put(r.Session+"/"+r.ID, event{source: usage.ToolCopilot, profile: "github-copilot", model: r.Model, at: at, credits: r.Nano,
			Metrics: usage.Metrics{Input: r.Fresh, Cached: r.Read, CacheWrite: r.Written, Output: r.Generated, Reasoning: r.Thinking}})
	}
	return nil
}

type field struct {
	n int64
	b []byte
}

func decode(b []byte) (map[uint64]field, error) {
	out := map[uint64]field{}
	r := bytes.NewReader(b)
	invalid := errors.New("invalid conversation metadata")
	for r.Len() > 0 {
		tag, err := binary.ReadUvarint(r)
		if err != nil || tag < 8 {
			return nil, invalid
		}
		var f field
		switch tag & 7 {
		case 0:
			v, err := binary.ReadUvarint(r)
			if err != nil || v > 1<<63-1 {
				return nil, invalid
			}
			f.n = int64(v)
		case 1, 2, 5:
			size := uint64(4)
			if tag&7 == 1 {
				size = 8
			}
			if tag&7 == 2 {
				size, err = binary.ReadUvarint(r)
			}
			if err != nil || size > 1<<63-1 || int64(size) > int64(r.Len()) {
				return nil, invalid
			}
			start := len(b) - r.Len()
			f.b = b[start : start+int(size)]
			r.Reset(b[start+int(size):])
		default:
			return nil, invalid
		}
		out[tag>>3] = f
	}
	return out, nil
}

type blob struct {
	Idx  int
	Data string
}

func (b blob) fields() (map[uint64]field, error) {
	raw, err := hex.DecodeString(b.Data)
	if err != nil {
		return nil, err
	}
	return decode(raw)
}

func (l *ledger) antigravity(path string) error {
	names := map[int64]string{}
	gens, err := query[blob](path, "SELECT idx, hex(data) AS data FROM gen_metadata ORDER BY idx")
	if err != nil {
		tables, e := query[struct{ Name string }](path, "SELECT name FROM sqlite_master WHERE name='gen_metadata'")
		if e != nil || len(tables) > 0 {
			return err
		}
	}
	for _, g := range gens {
		top, err := g.fields()
		if err != nil {
			return err
		}
		info, err := decode(top[1].b)
		if err != nil {
			return err
		}
		if name := string(info[19].b); name != "" {
			names[info[3].n] = name
		}
	}
	steps, err := query[blob](path, "SELECT idx, hex(metadata) AS data FROM steps WHERE metadata IS NOT NULL ORDER BY idx")
	if err != nil {
		return err
	}
	for _, s := range steps {
		top, err := s.fields()
		if err != nil {
			return err
		}
		if top[9].b == nil {
			continue
		}
		u, err := decode(top[9].b)
		if err != nil {
			return err
		}
		ts, err := decode(top[1].b)
		if err != nil {
			return err
		}
		in := u[2].n + u[4].n + u[5].n
		if in+u[3].n == 0 {
			continue
		}
		if ts[1].n == 0 {
			return errors.New("missing conversation timestamp")
		}
		model := first(names[u[1].n], fmt.Sprintf("antigravity-model-%d", u[1].n))
		id := first(string(u[7].b), fmt.Sprintf("%s/%d", filepath.Base(path), s.Idx))
		l.put(id, event{source: usage.ToolAntigravity, profile: "google", model: model, at: time.Unix(ts[1].n, ts[2].n),
			Metrics: usage.Metrics{Input: in, Cached: u[5].n, CacheWrite: u[4].n, Output: u[3].n, Reasoning: u[9].n}})
	}
	return nil
}
