package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type UsageItem struct {
	Date     time.Time
	Product  string
	SKU      string
	Model    string
	Unit     string
	Quantity float64
	Gross    float64
	Net      float64
}

func CopilotUsage(ctx context.Context, run Run, month string) ([]UsageItem, error) {
	t, err := Month(month)
	if err != nil {
		return nil, err
	}
	login, _, err := ghIdentity(ctx, run)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("/users/%s/settings/billing/usage?year=%d&month=%d", login, t.Year(), t.Month())
	b, err := run(ctx, "gh", "api", "--hostname", "github.com", "--method", "GET", "-H", "Accept: application/vnd.github+json", "-H", "X-GitHub-Api-Version: 2026-03-10", endpoint)
	if err != nil {
		return nil, explainGH(err, "users", login)
	}
	var raw struct {
		Items *[]struct {
			Date     string   `json:"date"`
			Product  string   `json:"product"`
			SKU      string   `json:"sku"`
			Model    string   `json:"model"`
			Unit     string   `json:"unitType"`
			Quantity *float64 `json:"quantity"`
			Gross    *float64 `json:"grossAmount"`
			Net      *float64 `json:"netAmount"`
		} `json:"usageItems"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	if raw.Items == nil {
		return nil, fmt.Errorf("GitHub response missing usageItems")
	}
	var out []UsageItem
	for _, x := range *raw.Items {
		if !strings.Contains(strings.ToLower(x.Product), "copilot") {
			continue
		}
		if x.Quantity == nil || x.Gross == nil || x.Net == nil {
			return nil, fmt.Errorf("Copilot usage item missing quantity or amount")
		}
		d, err := time.Parse(time.RFC3339, x.Date)
		if err != nil {
			return nil, fmt.Errorf("Copilot usage item date %q: %w", x.Date, err)
		}
		out = append(out, UsageItem{Date: d.UTC(), Product: x.Product, SKU: x.SKU, Model: x.Model, Unit: x.Unit,
			Quantity: *x.Quantity, Gross: *x.Gross, Net: *x.Net})
	}
	return out, nil
}

func FoundryResources(ctx context.Context, run Run, a Account) ([]string, error) {
	switch {
	case len(a.Resources) > 0:
		return a.Resources, nil
	case len(a.Endpoints) > 0:
		ids, _, err := resolveEndpoints(ctx, run, a.Endpoints)
		return ids, err
	}
	sub := a.Subscription
	if sub == "" {
		var err error
		if sub, err = azSubscription(ctx, run); err != nil {
			return nil, err
		}
	}
	return azResources(ctx, run, sub)
}

func DiscoverFoundry(ctx context.Context, run Run) ([]Account, error) {
	q := "resources | where type =~ 'microsoft.cognitiveservices/accounts' | project id, subscriptionId"
	b, err := run(ctx, "az", "graph", "query", "-q", q, "--first", "1000", "--query", "data", "--output", "json", "--only-show-errors")
	if err != nil {
		return nil, explainAz(err, "")
	}
	var rows []endpointRow
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, err
	}
	bySub := map[string][]string{}
	var subs []string
	for _, x := range rows {
		if !subscriptionRE.MatchString(x.SubscriptionID) {
			continue
		}
		if bySub[x.SubscriptionID] == nil {
			subs = append(subs, x.SubscriptionID)
		}
		bySub[x.SubscriptionID] = append(bySub[x.SubscriptionID], x.ID)
	}
	if len(subs) == 0 {
		return nil, &Error{Msg: "the Azure CLI is not signed in to any tenant with a Foundry (Cognitive Services) account",
			Fix: "az login --tenant <the tenant with your Foundry resource>, or list it in dashboard.json"}
	}
	out := make([]Account, 0, len(subs))
	for _, s := range subs {
		out = append(out, Account{Provider: "azure", Subscription: s, Resources: bySub[s]})
	}
	return out, nil
}
