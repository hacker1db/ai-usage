package history

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ai-usage/internal/usage"
)

const pythonStore = `{"columns":["hour","tool","profile","model","requests","input","cached","cache_write","output","reasoning","total","sessions","copilot_aiu"],
"rows":[["2026-11-07T09:00","claude-code","personal","claude-opus",5,1000,800,50,40,0,1040,1,0.0]],
"sessions":[{"tool":"claude-code","profile":"personal","id":"s1","title":null,"title_src":null,"project":"x","path":null,"repo":null,
"branch":"main","first":"2026-11-07T17:00:00+00:00","last":"2026-11-07T17:30:00+00:00","active_min":10,"requests":5,"total":1040,
"uncached":240,"output":40,"model":"claude-opus","detail":{"prompts":["hi"],"files":[["~/a.go",2]],"files_total":1,"commands":[],"tools":[["Edit",2]],"refs":[],"models":[["claude-opus",5]]}}]}`

func TestLoadsPythonStoreAndKeepsLargerRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	if err := os.WriteFile(path, []byte(pythonStore), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(path, false)
	if s.Warning != "" {
		t.Fatal(s.Warning)
	}
	rows := s.Since("2026-11-01T00:00")
	if len(rows) != 1 || rows[0].Requests != 5 || rows[0].T.IsZero() {
		t.Fatalf("rows = %+v", rows)
	}
	x, ok := s.Session("claude-code|personal|s1")
	if !ok || x.Detail == nil || x.Detail.Files[0] != (usage.Count{Name: "~/a.go", N: 2}) {
		t.Fatalf("session = %+v", x)
	}

	smaller := rows[0]
	smaller.Requests = 2
	held, err := s.Merge([]HourRow{smaller}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := held[smaller.Key()]; !ok || s.Since("2026-11-01T00:00")[0].Requests != 5 {
		t.Fatal("smaller live row replaced the stored one")
	}

	larger := rows[0]
	larger.Requests = 9
	if _, err := s.Merge([]HourRow{larger}, nil); err != nil {
		t.Fatal(err)
	}
	if got := Open(path, false).Since("2026-11-01T00:00")[0].Requests; got != 9 {
		t.Fatalf("reloaded requests = %d, want 9", got)
	}
}

func TestReadOnlyNeverWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	s := Open(path, true)
	r := FromUsage(usage.Row{Key: usage.Key{Bucket: "2026-11-07T09:00", Tool: "codex", Profile: "p", Model: "m"}, Metrics: usage.Metrics{Requests: 1}})
	if _, err := s.Merge([]HourRow{r}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("read-only store wrote %s", path)
	}
}

func TestUpgradesLegacyLayoutWithoutLosingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	if err := os.WriteFile(path, []byte(pythonStore), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(path, false)
	row := s.Since("2026-11-07T00:00")[0]
	if row.CacheWrite1h != 0 {
		t.Fatalf("legacy row CacheWrite1h = %d", row.CacheWrite1h)
	}
	row.Requests, row.CacheWrite1h = 6, 30
	if _, err := s.Merge([]HourRow{row}, nil); err != nil {
		t.Fatal(err)
	}
	re := Open(path, false)
	if re.Warning != "" {
		t.Fatal(re.Warning)
	}
	got := re.Since("2026-11-07T00:00")
	if len(got) != 1 || got[0].CacheWrite1h != 30 || got[0].Requests != 6 {
		t.Fatalf("reloaded = %+v", got)
	}
	if _, ok := re.Session("claude-code|personal|s1"); !ok {
		t.Fatal("session lost in upgrade")
	}
}

func TestKeepsRowsFromFourteenColumnLayout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	body := `{"columns":["hour","tool","profile","model","requests","input","cached","cache_write","output","reasoning","total","sessions","copilot_aiu","cache_write_1h"],` +
		`"rows":[["2026-11-07T09:00","codex","p","m",3,10,0,0,5,0,15,1,0,0]],"sessions":[]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(path, true)
	rows := s.Since("2026-11-07T00:00")
	if s.Warning != "" || len(rows) != 1 || rows[0].Requests != 3 || rows[0].Machine != "" {
		t.Fatalf("warning %q rows %+v", s.Warning, rows)
	}
}

func TestSaveKeepsLayoutOlderBinariesRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	s := Open(path, false)
	r := FromUsage(usage.Row{Key: usage.Key{Bucket: "2026-11-07T09:00", Tool: "codex", Profile: "p", Model: "m"}, Metrics: usage.Metrics{Requests: 1}})
	r.Machine = "mini"
	if _, err := s.Merge([]HourRow{r}, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Columns []string            `json:"columns"`
		Rows    [][]json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Columns) != 14 || len(f.Rows) != 1 || len(f.Rows[0]) != 14 {
		t.Fatalf("%v %v %v", err, f.Columns, f.Rows)
	}
}

func TestOversizedHeaderStartsFreshWithoutPanic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hourly.json")
	cols, _ := json.Marshal(append(append([]string{}, Columns...), "extra"))
	if err := os.WriteFile(path, []byte(`{"columns":`+string(cols)+`,"rows":[],"sessions":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := Open(path, true); s.Warning == "" {
		t.Fatal("accepted unknown layout")
	}
}
