package m365

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const GraphBase = "https://graph.microsoft.com"

const Scope = "https://graph.microsoft.com/.default"

type Day struct {
	RefreshDate  string `json:"reportRefreshDate"`
	Date         string `json:"reportSelectedDate"`
	UPN          string `json:"userPrincipalName"`
	Actions      int64  `json:"allAppsCopilotActionCount"`
	ChatQueries  int64  `json:"m365ChatQueriesSubmitted"`
	WebPrompts   int64  `json:"businessChatWebPromptsCount"`
	IsActive     bool   `json:"isActive"`
	Teams        bool   `json:"isActiveInTeams"`
	Word         bool   `json:"isActiveInWord"`
	PowerPoint   bool   `json:"isActiveInPowerPoint"`
	Excel        bool   `json:"isActiveInExcel"`
	Outlook      bool   `json:"isActiveInOutlook"`
	OneNote      bool   `json:"isActiveInOneNote"`
	Loop         bool   `json:"isActiveInLoop"`
	M365Chat     bool   `json:"isActiveInM365Chat"`
	BizChatWeb   bool   `json:"isActiveInBusinessChatWeb"`
	Edge         bool   `json:"isActiveInEdge"`
	CopilotApp   bool   `json:"isActiveInM365CopilotChatCopilotApp"`
	DisplayName  string `json:"displayName,omitempty"`
	FetchedAtUTC string `json:"fetchedAt,omitempty"`
}

func (d Day) Apps() []string {
	var out []string
	for _, a := range []struct {
		on   bool
		name string
	}{{d.Teams, "Teams"}, {d.Outlook, "Outlook"}, {d.Word, "Word"}, {d.Excel, "Excel"},
		{d.PowerPoint, "PowerPoint"}, {d.OneNote, "OneNote"}, {d.Loop, "Loop"}, {d.M365Chat, "M365 Chat"},
		{d.BizChatWeb, "Chat (web)"}, {d.Edge, "Edge"}, {d.CopilotApp, "Copilot app"}} {
		if a.on {
			out = append(out, a.name)
		}
	}
	return out
}

type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type invalidator interface {
	Invalidate(rejected string)
}

type Client struct {
	Base   string
	HTTP   *http.Client
	Tokens TokenSource

	Sleep func(time.Duration)
}

var ErrNoRows = errors.New("no report rows for this user; if the tenant conceals user names in reports, ask an admin to show them, or pass the concealed id as -upn")

func (c *Client) FetchDay(ctx context.Context, date string) ([]Day, error) {
	base := c.Base
	if base == "" {
		base = GraphBase
	}
	next := base + "/beta/copilot/reports/getMicrosoft365CopilotUsageUserDetailByDate(date=" + date + ")"
	var out []Day
	for pages := 0; next != ""; pages++ {
		if pages > 500 {
			return nil, errors.New("too many report pages")
		}

		if !strings.HasPrefix(next, base+"/") {
			return nil, fmt.Errorf("refusing nextLink outside %s", base)
		}
		var page struct {
			Value    []Day  `json:"value"`
			NextLink string `json:"@odata.nextLink"`
		}
		if err := c.get(ctx, next, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Value...)
		next = page.NextLink
	}
	return out, nil
}

func (c *Client) get(ctx context.Context, url string, v any) error {
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	refreshed := false
	for attempt := 0; ; attempt++ {
		tok, err := c.Tokens.Token(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		switch {
		case resp.StatusCode == http.StatusOK:
			return json.Unmarshal(body, v)
		case resp.StatusCode == http.StatusUnauthorized && !refreshed:
			if inv, ok := c.Tokens.(invalidator); ok {
				refreshed = true
				inv.Invalidate(tok)
				continue
			}
		case (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && attempt < 4:
			wait := time.Duration(attempt+1) * 5 * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 && s <= 300 {
				wait = time.Duration(s) * time.Second
			}
			sleep(wait)
			continue
		}
		return graphError(resp.StatusCode, body)
	}
}

type GraphError struct {
	Status int
	Msg    string
}

func (e *GraphError) Error() string { return fmt.Sprintf("graph %d: %s", e.Status, e.Msg) }

func graphError(status int, body []byte) error {
	var e struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &e) == nil && e.Error.Code != "" {
		msg = e.Error.Code + ": " + e.Error.Message
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	hint := ""
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		hint = " (needs Reports.Read.All with admin consent, plus a reporting role such as Reports Reader for a signed-in user)"
	}
	return &GraphError{Status: status, Msg: msg + hint}
}

const (
	defaultSyncDays = 8
	maxSyncDays     = 28
)

func (c *Client) Sync(ctx context.Context, upn string, now time.Time) ([]Day, error) {
	return c.SyncFrom(ctx, upn, now, "")
}

func (c *Client) SyncFrom(ctx context.Context, upn string, now time.Time, from string) ([]Day, error) {
	refresh, probed := "", ""
	var probedRows []Day
	for back := 2; back <= 10 && refresh == ""; back++ {
		date := now.UTC().AddDate(0, 0, -back).Format("2006-01-02")
		rows, err := c.FetchDay(ctx, date)
		var ge *GraphError
		if errors.As(err, &ge) && ge.Status == http.StatusBadRequest {
			continue
		}
		if err != nil {
			return nil, err
		}
		probed, probedRows = date, rows
		for _, d := range rows {
			if d.RefreshDate > refresh {
				refresh = d.RefreshDate
			}
		}
	}
	end, err := time.Parse("2006-01-02", refresh)
	if err != nil {
		return nil, ErrNoRows
	}
	fetched := now.UTC().Format(time.RFC3339)
	var out []Day
	seen := map[string]bool{}
	for i := syncSpan(end, from) - 1; i >= 0; i-- {
		date := end.AddDate(0, 0, -i).Format("2006-01-02")
		rows := probedRows
		if date != probed {
			if rows, err = c.FetchDay(ctx, date); err != nil {
				return out, fmt.Errorf("%s: %w", date, err)
			}
		}
		for _, d := range rows {
			if !strings.EqualFold(d.UPN, upn) || seen[d.Date] {
				continue
			}
			if d.Date == "" {
				d.Date = date
			}
			seen[d.Date] = true
			d.FetchedAtUTC = fetched
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, ErrNoRows
	}
	return out, nil
}

func syncSpan(end time.Time, from string) int {
	start, err := time.Parse("2006-01-02", from)
	if err != nil {
		return defaultSyncDays
	}
	days := int(end.Sub(start).Hours()/24) + 1
	return min(max(days, defaultSyncDays), maxSyncDays)
}

type Store struct {
	UPN       string         `json:"upn"`
	Days      map[string]Day `json:"days"`
	Synced    time.Time      `json:"synced,omitempty"`
	LastError string         `json:"last_error,omitempty"`
}

func (s Store) Latest() string {
	latest := ""
	for d := range s.Days {
		if d > latest {
			latest = d
		}
	}
	return latest
}

func (s Store) LastSync() time.Time {
	if !s.Synced.IsZero() {
		return s.Synced
	}
	var t time.Time
	for _, d := range s.Days {
		if f, err := time.Parse(time.RFC3339, d.FetchedAtUTC); err == nil && f.After(t) {
			t = f
		}
	}
	return t
}

func Load(path string) (Store, error) {
	s := Store{Days: map[string]Day{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if s.Days == nil {
		s.Days = map[string]Day{}
	}
	return s, nil
}

func (s *Store) Merge(upn string, days []Day) {
	if !strings.EqualFold(s.UPN, upn) {
		s.UPN, s.Days = upn, map[string]Day{}
	}
	for _, d := range days {
		s.Days[d.Date] = d
	}
}

func (s Store) Sorted() []Day {
	out := make([]Day, 0, len(s.Days))
	for _, d := range s.Days {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

func (s Store) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}

	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
