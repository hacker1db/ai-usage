package reconcile

import (
	"context"
	"strings"

	"ai-usage/internal/billing"
	"ai-usage/internal/usage"
)

type Copilot struct {
	Run billing.Run
}

func (Copilot) Name() string { return "copilot" }

func (c Copilot) Fetch(ctx context.Context, w Window, l Local) []Result {
	r := Result{Source: "github-copilot", Profile: "personal",
		Authority: "gh api /users/{login}/settings/billing/usage (enhanced billing, product copilot)"}
	local := l.Sum(w, func(k usage.Key) bool { return k.Tool == usage.ToolCopilot })
	r.LocalTokens = local.Metrics.Total
	var gross, credits float64
	creditUnits := false
	for _, month := range w.Months() {
		items, err := billing.CopilotUsage(ctx, c.Run, month)
		if err != nil {
			r.Login, r.Message, r.Fix = Classify(err)
			return []Result{r}
		}
		for _, it := range items {
			if !w.Contains(it.Date) {
				continue
			}
			gross += it.Gross
			if isCreditUnit(it.Unit) {
				credits += it.Quantity
				creditUnits = true
			}
		}
	}
	r.Login = LoginOK
	r.Metrics = append(r.Metrics, Metric{Name: MetricCost, Truth: gross, Collected: local.Cost.USD})
	if creditUnits || local.Credits > 0 {
		r.Metrics = append(r.Metrics, Metric{Name: MetricCredits, Truth: credits, Collected: local.Credits})
	}
	if gross == 0 && local.Cost.USD > 0 {
		r.Message = "GitHub billed no Copilot usage to this personal account; a seat from an organization is billed to the organization"
	}
	return []Result{r}
}

func isCreditUnit(u string) bool {
	u = strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(u))
	return u == "aicredits" || u == "aicredit"
}
