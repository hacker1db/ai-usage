package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/usage"
)

const FoundryProfile = "work-foundry"

var tokenMetricSets = [][2]string{{"InputTokens", "OutputTokens"}, {"ProcessedPromptTokens", "GeneratedTokens"}}

type Azure struct {
	Run      billing.Run
	Accounts []billing.Account
}

func (Azure) Name() string { return "azure" }

func (a Azure) Fetch(ctx context.Context, w Window, l Local) []Result {
	local := l.Sum(w, func(k usage.Key) bool { return k.Profile == FoundryProfile && k.Tool != usage.ToolProxy })
	accounts := a.Accounts
	if len(accounts) == 0 {
		found, err := billing.DiscoverFoundry(ctx, a.Run)
		if err != nil {
			r := Result{Source: "azure-foundry", Profile: FoundryProfile, LocalTokens: local.Metrics.Total,
				Authority: "az: Cost Management query (ActualCost) and Azure Monitor token metrics"}
			r.Login, r.Message, r.Fix = Classify(err)
			return []Result{r}
		}
		accounts = found
	}
	var out []Result
	for _, acct := range accounts {
		out = append(out, a.account(ctx, w, acct, local))
	}
	return out
}

func (a Azure) account(ctx context.Context, w Window, acct billing.Account, local LocalSum) Result {
	r := Result{Source: "azure-foundry", Profile: FoundryProfile, LocalTokens: local.Metrics.Total,
		Authority: "az: Cost Management query (ActualCost) and Azure Monitor token metrics"}
	if acct.Label != "" {
		r.Profile = FoundryProfile + ":" + acct.Label
	}
	fail := func(err error) Result {
		r.Login, r.Message, r.Fix = Classify(err)
		return r
	}
	cost := map[string]float64{}
	for _, month := range w.Months() {
		rep, err := acct.Fetch(ctx, a.Run, month)
		if err != nil {
			return fail(err)
		}
		for _, it := range rep.Items {
			d, err := time.Parse("2006-01-02", it.Date)
			if err != nil || !w.Contains(d) {
				continue
			}
			v, err := it.Net.Float64()
			if err != nil {
				continue
			}
			cost[it.Currency] += v
		}
		if strings.Contains(rep.Basis, "partial") {
			r.Message = rep.Basis
		}
	}
	ids, err := billing.FoundryResources(ctx, a.Run, acct)
	if err != nil {
		return fail(err)
	}
	var in, outTok float64
	for _, id := range ids {
		i, o, err := a.tokens(ctx, id, w)
		if err != nil {
			return fail(err)
		}
		in += i
		outTok += o
	}
	r.Login = LoginOK
	r.Metrics = append(r.Metrics,
		Metric{Name: MetricInput, Truth: in, Collected: float64(local.Metrics.Input)},
		Metric{Name: MetricOutput, Truth: outTok, Collected: float64(local.Metrics.Output)})
	for cur, v := range cost {
		if cur == "USD" {
			r.Metrics = append(r.Metrics, Metric{Name: MetricCost, Truth: v, Collected: local.Cost.USD})
			continue
		}
		r.Message = strings.TrimPrefix(r.Message+"; Azure billed in "+cur+", so cost is not compared with the USD estimate", "; ")
	}
	return r
}

func (a Azure) tokens(ctx context.Context, id string, w Window) (float64, float64, error) {
	var lastErr error
	for _, set := range tokenMetricSets {
		b, err := a.Run(ctx, "az", "monitor", "metrics", "list", "--resource", id, "--metrics", set[0], set[1],
			"--start-time", w.Start.Format(time.RFC3339), "--end-time", w.End.Format(time.RFC3339),
			"--interval", "P1D", "--aggregation", "Total", "--output", "json", "--only-show-errors")
		if err != nil {
			var ce *billing.CLIError
			if errors.As(err, &ce) && strings.Contains(strings.ToLower(ce.Stderr), "does not exist") {
				lastErr = err
				continue
			}
			return 0, 0, billingAz(err)
		}
		totals, err := metricTotals(b)
		if err != nil {
			return 0, 0, err
		}
		return totals[set[0]], totals[set[1]], nil
	}
	return 0, 0, lastErr
}

func billingAz(err error) error {
	var ce *billing.CLIError
	if !errors.As(err, &ce) {
		return err
	}
	out := ce.Stderr
	switch {
	case strings.Contains(out, "AADSTS") || strings.Contains(out, "az login"):
		return &billing.Error{Msg: "the Azure CLI sign-in expired or needs reauthentication", Fix: "az login", Err: err}
	case strings.Contains(out, "AuthorizationFailed") || strings.Contains(out, "does not have authorization"):
		return &billing.Error{Msg: "your Azure account can't read Azure Monitor metrics for the Foundry resource",
			Fix: "ask the resource owner for the Monitoring Reader role", Err: err}
	}
	return err
}

func metricTotals(b []byte) (map[string]float64, error) {
	var raw struct {
		Value []struct {
			Name struct {
				Value string `json:"value"`
			} `json:"name"`
			Timeseries []struct {
				Data []struct {
					Total *float64 `json:"total"`
				} `json:"data"`
			} `json:"timeseries"`
		} `json:"value"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, m := range raw.Value {
		for _, ts := range m.Timeseries {
			for _, d := range ts.Data {
				if d.Total != nil {
					out[m.Name.Value] += *d.Total
				}
			}
		}
	}
	return out, nil
}
