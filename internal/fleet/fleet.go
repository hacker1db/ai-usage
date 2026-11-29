package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"ai-usage/internal/history"
	"ai-usage/internal/sources"
)

const (
	ExportVersion  = 1
	DefaultCommand = "ai-usage"
	FetchEvery     = 5 * time.Minute
	fetchTimeout   = 2 * time.Minute
	maxExportBytes = 64 << 20
	hourLayout     = "2006-01-02T15:04Z07:00"
	maxRows        = 200000
	maxPairs       = 256
	maxLabel       = 256
)

type Machine struct {
	Name    string `json:"name"`
	SSH     string `json:"ssh"`
	Command string `json:"command"`
}

var (
	nameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	sshRE     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@-]{0,252}$`)
	commandRE = regexp.MustCompile(`^[A-Za-z0-9_~/][A-Za-z0-9_~/.-]{0,511}$`)
)

func ValidName(s string) bool { return nameRE.MatchString(s) }

func (m Machine) validate() error {
	switch {
	case !nameRE.MatchString(m.Name):
		return fmt.Errorf("name %q must be lowercase letters, digits, dot, dash, or underscore", m.Name)
	case !sshRE.MatchString(m.SSH):
		return fmt.Errorf("ssh %q must be a host or user@host from your ssh config", m.SSH)
	case !commandRE.MatchString(m.Command):
		return fmt.Errorf("command %q must be a path to ai-usage on that machine", m.Command)
	}
	return nil
}

func LoadConfig(path string) ([]Machine, string) {
	if path == "" {
		return nil, ""
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, ""
	}
	name := filepath.Base(path)
	if err != nil {
		return nil, fmt.Sprintf("%s: %v", name, err)
	}
	var f struct {
		Machines []Machine `json:"machines"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Sprintf("%s: %v", name, err)
	}
	var out []Machine
	var problems []string
	seen := map[string]bool{LocalName(): true}
	for i, m := range f.Machines {
		if m.Command == "" {
			m.Command = DefaultCommand
		}
		if err := m.validate(); err != nil {
			problems = append(problems, fmt.Sprintf("machines[%d]: %v", i, err))
			continue
		}
		if seen[m.Name] {
			problems = append(problems, fmt.Sprintf("machines[%d]: name %q is used twice or is this machine", i, m.Name))
			continue
		}
		seen[m.Name] = true
		out = append(out, m)
	}
	return out, strings.Join(problems, "; ")
}

func LocalName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(strings.ToLower(h), ".")
	if !nameRE.MatchString(h) {
		return "this-machine"
	}
	return h
}

type Export struct {
	Version   int               `json:"version"`
	Machine   string            `json:"machine"`
	Generated time.Time         `json:"generated"`
	Columns   []string          `json:"columns"`
	Rows      []history.HourRow `json:"rows"`
}

func NewExport(machine string, rows []history.HourRow, now time.Time) Export {
	out := make([]history.HourRow, 0, len(rows))
	for _, r := range rows {
		if r.Machine != "" && r.Machine != machine {
			continue
		}
		r.Hour = r.T.UTC().Format(hourLayout)
		r.Machine = machine
		out = append(out, r)
	}
	return Export{Version: ExportVersion, Machine: machine, Generated: now.UTC(), Columns: history.Columns, Rows: out}
}

func Decode(b []byte, machine string) ([]history.HourRow, error) {
	var e Export
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, fmt.Errorf("export from %s is not valid JSON", machine)
	}
	if e.Version != ExportVersion || !slices.Equal(e.Columns, history.Columns) {
		return nil, fmt.Errorf("export from %s has version %d and %d columns; update ai-usage on both machines", machine, e.Version, len(e.Columns))
	}
	if len(e.Rows) > maxRows {
		return nil, fmt.Errorf("export from %s has more than %d rows", machine, maxRows)
	}
	latest := time.Now().Add(time.Hour)
	pairs := map[[2]string]bool{}
	out := make([]history.HourRow, 0, len(e.Rows))
	for _, r := range e.Rows {
		t, err := time.Parse(hourLayout, r.Hour)
		if err != nil || t.After(latest) {
			return nil, fmt.Errorf("export from %s has a row with an invalid hour", machine)
		}
		if !validLabel(r.Tool) || !validLabel(r.Profile) || (r.Model != "" && !validLabel(r.Model)) {
			return nil, fmt.Errorf("export from %s has a row with an invalid tool, profile, or model name", machine)
		}
		if r.Requests < 0 || r.Input < 0 || r.Cached < 0 || r.CacheWrite < 0 || r.CacheWrite1h < 0 ||
			r.Output < 0 || r.Reasoning < 0 || r.Total < 0 || r.Sessions < 0 || r.CopilotAIU < 0 {
			return nil, fmt.Errorf("export from %s has a row with a negative count", machine)
		}
		if pairs[[2]string{r.Tool, r.Profile}] = true; len(pairs) > maxPairs {
			return nil, fmt.Errorf("export from %s has more than %d tool and profile pairs", machine, maxPairs)
		}
		r.T = t.Local()
		r.Hour = r.T.Format("2006-01-02T15:04")
		r.Machine = machine
		out = append(out, r)
	}
	return out, nil
}

func validLabel(s string) bool {
	if s == "" || len(s) > maxLabel || !utf8.ValidString(s) {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

type Run func(ctx context.Context, name string, args ...string) (stdout []byte, stderr string, err error)

const maxStderrBytes = 8 << 10

type headBuffer struct {
	b   []byte
	max int
}

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := h.max - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

var errTooLarge = errors.New("output too large")

func Command(ctx context.Context, name string, args ...string) ([]byte, string, error) {
	return capped(ctx, maxExportBytes, name, args...)
}

func capped(ctx context.Context, limit int, name string, args ...string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	stderr := &headBuffer{max: maxStderrBytes}
	cmd.Stderr = stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, int64(limit)+1))
	if len(out) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, "", errTooLarge
	}
	if err := cmd.Wait(); err != nil {
		return out, string(stderr.b), err
	}
	return out, string(stderr.b), readErr
}

func Fetch(ctx context.Context, run Run, m Machine, days int) ([]history.HourRow, error) {
	if err := m.validate(); err != nil {
		return nil, err
	}
	remote := m.Command + " export -days " + strconv.Itoa(days)
	out, stderr, err := run(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "ClearAllForwardings=yes", m.SSH, remote)
	if errors.Is(err, errTooLarge) || len(out) > maxExportBytes {
		return nil, fmt.Errorf("export from %s is larger than %d MB", m.Name, maxExportBytes>>20)
	}
	if err != nil {
		return nil, explain(m, stderr, err)
	}
	return Decode(out, m.Name)
}

func explain(m Machine, stderr string, err error) error {
	low := strings.ToLower(stderr)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return fmt.Errorf("ssh is not installed on this machine")
	case strings.Contains(low, "permission denied"):
		return fmt.Errorf("%s refused your SSH key; run: ssh-copy-id %s", m.SSH, m.SSH)
	case strings.Contains(low, "host key verification failed"):
		return fmt.Errorf("%s's host key is not trusted yet; run once: ssh %s true", m.SSH, m.SSH)
	case strings.Contains(low, "could not resolve") || strings.Contains(low, "timed out") ||
		strings.Contains(low, "no route") || strings.Contains(low, "connection refused"):
		return fmt.Errorf("%s is unreachable (asleep, offline, or Remote Login is off)", m.SSH)
	case strings.Contains(low, "command not found") || strings.Contains(low, "no such file"):
		return fmt.Errorf("ai-usage is not on %s's ssh PATH; set \"command\" to its full path, e.g. /opt/homebrew/bin/ai-usage", m.Name)
	case strings.Contains(low, "unknown command") && strings.Contains(low, "export"):
		return fmt.Errorf("ai-usage on %s is too old for export; update it there", m.Name)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Errorf("ssh %s %s export failed with exit status %d; run it by hand to see why", m.SSH, m.Command, ee.ExitCode())
	}
	return fmt.Errorf("ssh %s failed: %w", m.SSH, err)
}

type entry struct {
	rows    []history.HourRow
	err     string
	checked time.Time
	good    time.Time
	target  string
}

type Pool struct {
	run    Run
	config string
	days   int

	syncMu   sync.Mutex
	mu       sync.Mutex
	machines []Machine
	warning  string
	state    map[string]*entry
}

func NewPool(run Run, configPath string, days int) *Pool {
	if run == nil {
		run = Command
	}
	return &Pool{run: run, config: configPath, days: days, state: map[string]*entry{}}
}

func (p *Pool) Loop(ctx context.Context, wake func()) {
	t := time.NewTicker(FetchEvery)
	defer t.Stop()
	for {
		p.Sync(ctx)
		wake()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *Pool) Sync(ctx context.Context) {
	p.syncMu.Lock()
	defer p.syncMu.Unlock()
	machines, warn := LoadConfig(p.config)
	p.mu.Lock()
	p.machines, p.warning = machines, warn
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, m := range machines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, fetchTimeout)
			defer cancel()
			rows, err := Fetch(c, p.run, m, p.days+1)
			p.mu.Lock()
			defer p.mu.Unlock()
			target := m.SSH + " " + m.Command
			e := p.state[m.Name]
			if e == nil || e.target != target {
				e = &entry{target: target}
				p.state[m.Name] = e
			}
			e.checked = time.Now()
			if err != nil {
				e.err = err.Error()
				return
			}
			e.rows, e.err, e.good = rows, "", e.checked
		}()
	}
	wg.Wait()
}

func (p *Pool) Current() ([]history.HourRow, []sources.Status, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var rows []history.HourRow
	var status []sources.Status
	for _, m := range p.machines {
		st := sources.Status{Source: "machine " + m.Name, Path: "ssh " + m.SSH, Status: "pending"}
		if e := p.state[m.Name]; e != nil && e.target == m.SSH+" "+m.Command {
			rows = append(rows, e.rows...)
			for _, r := range e.rows {
				st.Requests += int(r.Requests)
			}
			st.Status = "ok"
			if e.err != "" {
				st.Status = "unreachable"
				st.Errors = []string{e.err}
				if len(e.rows) > 0 {
					st.Errors = append(st.Errors, "showing its data from "+e.good.Local().Format("Jan 2 15:04"))
				}
			}
		}
		status = append(status, st)
	}
	return rows, status, p.warning
}
