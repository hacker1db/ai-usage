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
		if name != "ssh" || !strings.Contains(joined, "BatchMode=yes") || !strings.HasSuffix(joined, "me@mini.local /opt/homebrew/bin/ai-usage export -days 35") {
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
