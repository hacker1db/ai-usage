package sources

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"strings"
	"time"

	"ai-usage/internal/usage"
)

const ToolProviderGap = "provider-gap"

const ReconcileStaleAfter = 7 * 24 * time.Hour

type reconcileFile struct {
	Generated time.Time `json:"generated"`
	Results   []struct {
		Source  string `json:"source"`
		Login   string `json:"login"`
		Message string `json:"message"`
		Fix     string `json:"fix"`
		Metrics []struct {
			Name      string  `json:"metric"`
			Model     string  `json:"model"`
			Truth     float64 `json:"truth"`
			Collected float64 `json:"collected"`
		} `json:"metrics"`
		Gaps []struct {
			Date   string `json:"date"`
			Model  string `json:"model"`
			Input  int64  `json:"input_tokens"`
			Output int64  `json:"output_tokens"`
		} `json:"gaps"`
	} `json:"results"`
}

func CollectReconcile(agg *usage.Aggregator, path string, now time.Time) []Status {
	path = usage.ExpandHome(path)
	gap := Status{Source: ToolProviderGap, Path: usage.Tilde(path)}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		gap.Status = "not found: run ai-usage reconcile to compare with provider-reported usage"
		return []Status{gap}
	case err != nil:
		gap.Status = "error: " + err.Error()
		return []Status{gap}
	}
	var f reconcileFile
	if err := json.Unmarshal(raw, &f); err != nil {
		gap.Status = "error: " + err.Error()
		return []Status{gap}
	}
	age := ""
	if now.Sub(f.Generated) > ReconcileStaleAfter {
		age = "; checked " + f.Generated.Local().Format("2006-01-02") + ", run ai-usage reconcile"
	}
	out := []Status{gap}
	for _, r := range f.Results {
		st := Status{Source: "provider check · " + r.Source, Path: usage.Tilde(path)}
		for _, g := range r.Gaps {
			day, err := time.Parse("2006-01-02", g.Date)
			if err != nil {
				continue
			}
			if agg.Add(ToolProviderGap, r.Source, usage.Record{Model: g.Model, Time: day.Add(12 * time.Hour),
				Input: g.Input, Output: g.Output}) {
				out[0].Requests++
			}
		}
		st.Status = reconcileStatus(r.Login, r.Message, r.Fix, drift(r.Metrics), len(r.Gaps) > 0) + age
		out = append(out, st)
	}
	out[0].Status = "ok" + age
	return out
}

func drift(ms []struct {
	Name      string  `json:"metric"`
	Model     string  `json:"model"`
	Truth     float64 `json:"truth"`
	Collected float64 `json:"collected"`
}) string {
	var worst string
	var worstRel float64
	for _, m := range ms {
		abs := math.Abs(m.Collected - m.Truth)
		floor := 1.0
		if m.Name == "cost_usd" {
			floor = 0.01
		}
		rel := 1.0
		if m.Truth != 0 {
			rel = abs / math.Abs(m.Truth)
		}
		if abs < floor || rel <= 0.02 || rel <= worstRel {
			continue
		}
		worstRel = rel
		worst = fmt.Sprintf("%s %s: local %s vs provider %s (%.0f%% off)", m.Model, m.Name, figure(m.Name, m.Collected),
			figure(m.Name, m.Truth), rel*100)
	}
	return strings.TrimSpace(worst)
}

func figure(metric string, v float64) string {
	if metric == "cost_usd" {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

func reconcileStatus(login, msg, fix, worst string, gaps bool) string {
	switch login {
	case "unreachable":
		return "unreachable: " + clip(msg, 160)
	case "ok":
	default:
		s := "blocked: " + login + " sign-in: " + clip(msg, 160)
		if fix != "" {
			s += "; fix: " + clip(fix, 160)
		}
		return s
	}
	if worst == "" {
		return "match: provider figures agree with local logs"
	}
	s := "drift: " + worst
	if gaps {
		s += "; provider-only usage is added as " + ToolProviderGap
	}
	return s
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
