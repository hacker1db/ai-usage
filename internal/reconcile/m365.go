package reconcile

import (
	"context"
	"strings"
	"time"

	"ai-usage/internal/m365"
)

type M365 struct {
	Client *m365.Client
	UPN    func(ctx context.Context) (string, error)
	Store  string
	Now    func() time.Time
}

func (M365) Name() string { return "m365" }

func (p M365) Fetch(ctx context.Context, w Window, _ Local) []Result {
	r := Result{Source: "m365-copilot", Profile: "work-m365",
		Authority: "Microsoft Graph getMicrosoft365CopilotUsageUserDetailByDate (az sign-in)"}
	store, err := m365.Load(p.Store)
	if err != nil {
		r.Login, r.Message = LoginError, err.Error()
		return []Result{r}
	}
	upn := store.UPN
	if upn == "" {
		if upn, err = p.UPN(ctx); err != nil {
			r.Login, r.Message, r.Fix = Classify(err)
			return []Result{r}
		}
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	days, err := p.Client.SyncFrom(ctx, upn, now(), w.Start.Format("2006-01-02"))
	if err != nil {
		r.Login, r.Message, r.Fix = Classify(err)
		if len(store.Days) > 0 {
			r.Message += "; the dashboard shows the store from " + lastSync(store)
		}
		return []Result{r}
	}
	var truth, collected float64
	for _, d := range days {
		t, err := time.Parse("2006-01-02", d.Date)
		if err != nil || !w.Contains(t) || !strings.EqualFold(d.UPN, upn) {
			continue
		}
		truth += float64(d.Actions)
		collected += float64(store.Days[d.Date].Actions)
	}
	r.Login = LoginOK
	r.Metrics = []Metric{{Name: MetricActions, Truth: truth, Collected: collected}}
	if truth != collected {
		r.Message = "the local store is behind the Graph report; run ai-usage m365-sync"
	}
	return []Result{r}
}

func lastSync(s m365.Store) string {
	if t := s.LastSync(); !t.IsZero() {
		return t.Local().Format("2006-01-02")
	}
	return "an unknown date"
}
