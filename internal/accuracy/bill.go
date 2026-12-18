package accuracy

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/usage"
)

func Bill(path string, start, end time.Time, rows []Row) (Row, error) {
	var r billing.Report
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &r) != nil || r.Items == nil {
		return Row{}, errors.New("expected saved cost JSON")
	}
	month, err := time.Parse("2006-01", r.Month)
	if err != nil || !start.Equal(month) || !end.Equal(month.AddDate(0, 1, 0)) {
		return Row{}, errors.New("use TZ=UTC and the complete billing month")
	}
	if r.Provider != "github-copilot" && r.Provider != "azure-foundry" {
		return Row{}, errors.New("unsupported billing provider")
	}
	var usd, net float64
	for _, item := range r.Items {
		v, err := item.Net.Float64()
		if err != nil || item.Currency != "USD" {
			return Row{}, errors.New("billing comparison requires USD amounts")
		}
		net += v
	}
	for _, x := range rows {
		if x.Profile == "*" {
			continue
		}
		if r.Provider == "github-copilot" && x.Source == usage.ToolCopilot || r.Provider == "azure-foundry" && x.Profile == "work-foundry" {
			if x.Metric == "unpriced_tokens" {
				return Row{}, errors.New("incomplete reference pricing for billing scope")
			}
			if x.Metric == "cost" {
				usd += x.Truth
			}
		}
	}
	return metric(usage.Key{Tool: r.Provider, Profile: "*", Model: "*"}, start.Format(time.DateOnly), end.Format(time.DateOnly), "bill_gap", usd, net, math.Abs(usd-net)), nil
}
