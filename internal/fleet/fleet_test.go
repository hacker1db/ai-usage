package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ai-usage/internal/history"
	"ai-usage/internal/usage"
)

func row(machine string) history.HourRow {
	r := history.FromUsage(usage.Row{Key: usage.Key{Bucket: "2026-11-27T09:00", Tool: "codex", Profile: "personal-chatgpt", Model: "gpt-6.1-sol"},
		Metrics: usage.Metrics{Requests: 4, Input: 100, Output: 20, Total: 120}})
	r.Machine = machine
	return r
}

func TestExportRoundTripKeepsCountsAndTime(t *testing.T) {
	src := row("mini")
	body, err := json.Marshal(NewExport("mini", []history.HourRow{src, row("someone-else")}, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "someone-else") {
		t.Fatal("export leaked another machine's rows")
	}
	got, err := Decode(body, "fleet-mini")
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	g := got[0]
	if !g.T.Equal(src.T) || g.Hour != src.Hour || g.Requests != 4 || g.Total != 120 || g.Machine != "fleet-mini" {
		t.Fatalf("%+v vs %+v", g, src)
	}
}

func TestDecodeRejectsOtherVersions(t *testing.T) {
	for _, body := range []string{`nope`, `{"version":2,"columns":[]}`, `{"version":1,"columns":["hour"]}`} {
		if _, err := Decode([]byte(body), "m"); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

func TestFetchUsesBatchModeSSH(t *testing.T) {
	body, _ := json.Marshal(NewExport("mini", []history.HourRow{row("mini")}, time.Now()))
	run := func(_ context.Context, name string, args ...string) ([]byte, string, error) {
		joined := strings.Join(args, " ")
		if name != "ssh" || !strings.Contains(joined, "BatchMode=yes") || !strings.Contains(joined, "ClearAllForwardings=yes") || !strings.Contains(joined, "ForwardAgent=no") || !strings.HasSuffix(joined, "me@mini.local /opt/homebrew/bin/ai-usage export -days 35") {
			t.Fatalf("%s %s", name, joined)
		}
		return body, "", nil
	}
	rows, err := Fetch(context.Background(), run, Machine{Name: "mini", SSH: "me@mini.local", Command: "/opt/homebrew/bin/ai-usage"}, 35)
	if err != nil || len(rows) != 1 || rows[0].Machine != "mini" {
		t.Fatalf("%v %+v", err, rows)
	}
}

func TestFetchExplainsSSHFailures(t *testing.T) {
	cases := map[string]string{
		"me@mini: Permission denied (publickey).":                "ssh-copy-id",
		"Host key verification failed.":                          "ssh mini true",
		"ssh: connect to host mini port 22: Operation timed out": "unreachable",
		"zsh:1: command not found: ai-usage":                     "full path",
	}
	m := Machine{Name: "mini", SSH: "mini", Command: "ai-usage"}
	for stderr, want := range cases {
		_, err := Fetch(context.Background(), func(context.Context, string, ...string) ([]byte, string, error) {
			return nil, stderr, errors.New("exit status 255")
		}, m, 35)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q -> %v", stderr, err)
		}
	}
}

func TestLoadConfigRejectsUnsafeEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dashboard.json")
	body := `{"machines":[{"name":"mini","ssh":"mini.local"},{"name":"bad","ssh":"-oProxyCommand=x"},` +
		`{"name":"bad2","ssh":"h","command":"ai-usage; rm -rf ~"},{"name":"mini","ssh":"other"}]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ms, warn := LoadConfig(path)
	if len(ms) != 1 || ms[0].Command != DefaultCommand || strings.Count(warn, "machines[") != 3 {
		t.Fatalf("%+v %q", ms, warn)
	}
}

func TestPoolKeepsLastGoodRowsWhenMachineGoesOffline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dashboard.json")
	if err := os.WriteFile(path, []byte(`{"machines":[{"name":"mini","ssh":"mini"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(NewExport("mini", []history.HourRow{row("mini")}, time.Now()))
	up := true
	p := NewPool(func(context.Context, string, ...string) ([]byte, string, error) {
		if up {
			return body, "", nil
		}
		return nil, "ssh: Could not resolve hostname mini", errors.New("exit status 255")
	}, path, 35)
	p.Sync(context.Background())
	up = false
	p.Sync(context.Background())
	rows, status, _ := p.Current()
	if len(rows) != 1 || len(status) != 1 || status[0].Status != "unreachable" || !strings.Contains(strings.Join(status[0].Errors, " "), "showing its data from") {
		t.Fatalf("%+v %+v", rows, status)
	}
}

func TestCappedStopsReadingAtTheLimit(t *testing.T) {
	out, _, err := capped(context.Background(), 1024, "/usr/bin/yes")
	if !errors.Is(err, errTooLarge) || out != nil {
		t.Fatalf("%d bytes, %v", len(out), err)
	}
	out, stderr, err := capped(context.Background(), 1024, "/bin/sh", "-c", "printf ok; printf '%09000d' 0 >&2; exit 3")
	if err == nil || string(out) != "ok" || len(stderr) != maxStderrBytes {
		t.Fatalf("%q %d %v", out, len(stderr), err)
	}
}

func TestDecodeRejectsHostileRows(t *testing.T) {
	good := row("mini")
	good.Model = "claude-fable-5-2[1m]"
	mutate := map[string]func(*history.HourRow){
		"escape":   func(r *history.HourRow) { r.Profile = "p\x1b[2J" },
		"long":     func(r *history.HourRow) { r.Model = strings.Repeat("m", 300) },
		"negative": func(r *history.HourRow) { r.Total = -5 },
		"future":   func(r *history.HourRow) { r.T = time.Now().Add(48 * time.Hour) },
	}
	for name, f := range mutate {
		r := good
		f(&r)
		body, _ := json.Marshal(NewExport("mini", []history.HourRow{good, r}, time.Now()))
		if _, err := Decode(body, "mini"); err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	body, _ := json.Marshal(NewExport("mini", []history.HourRow{good}, time.Now()))
	if rows, err := Decode(body, "mini"); err != nil || rows[0].Model != good.Model {
		t.Fatalf("bracketed model rejected: %v", err)
	}
}

func TestPoolDropsRowsWhenMachineMovesToAnotherHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dashboard.json")
	write := func(host string) {
		if err := os.WriteFile(path, []byte(`{"machines":[{"name":"mini","ssh":"`+host+`"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body, _ := json.Marshal(NewExport("mini", []history.HourRow{row("mini")}, time.Now()))
	p := NewPool(func(_ context.Context, _ string, args ...string) ([]byte, string, error) {
		if strings.Contains(strings.Join(args, " "), "mini-old") {
			return body, "", nil
		}
		return nil, "Could not resolve hostname", errors.New("exit status 255")
	}, path, 35)
	write("mini-old")
	p.Sync(context.Background())
	write("mini-new")
	p.Sync(context.Background())
	if rows, status, _ := p.Current(); len(rows) != 0 || status[0].Status != "unreachable" {
		t.Fatalf("%+v %+v", rows, status)
	}
}

func TestCappedReturnsWhenAChildKeepsStderrOpen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := capped(ctx, 1024, "/bin/sh", "-c", "sleep 30 & sleep 30")
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("returned after %v: %v", time.Since(start), err)
	}
}
