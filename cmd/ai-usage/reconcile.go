package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"
	"time"

	"ai-usage/internal/billing"
	"ai-usage/internal/fep/token"
	"ai-usage/internal/m365"
	"ai-usage/internal/paths"
	"ai-usage/internal/reconcile"
	"ai-usage/internal/sources"
	"ai-usage/internal/usage"
)

var allProviders = []string{"copilot", "azure", "gemini", "m365", "unreachable"}

type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			*l = append(*l, x)
		}
	}
	return nil
}

func runReconcile(args []string) error {
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	days := fs.Int("days", 30, "window in complete UTC days, ending at the start of today (UTC)")
	dataDir := fs.String("data-dir", paths.DataDir(), "folder for the dated snapshot (reconcile/<date>.json)")
	config := fs.String("config", paths.ConfigFile(), "dashboard.json with billing accounts")
	asJSON := fs.Bool("json", false, "print the snapshot as JSON")
	rows := fs.Bool("rows", false, "print accuracy-harness rows (JSON lines)")
	save := fs.Bool("save", true, "store the snapshot in the data dir")
	var only, projects listFlag
	fs.Var(&only, "providers", "comma-separated subset of "+strings.Join(allProviders, ","))
	fs.Var(&projects, "gcp-project", "Google Cloud project with the Gemini API (repeatable; default: discover)")
	opts := sourceFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *days < 1 || *days > 90 {
		return fmt.Errorf("-days must be between 1 and 90")
	}
	if len(only) == 0 {
		only = allProviders
	}
	o := opts()
	o.ReconcileFile = ""
	now := time.Now()
	w := reconcile.LastDays(now, *days)
	local, _ := reconcile.CollectLocal(o, w)
	providers, err := buildProviders(only, o, *config, projects)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	snap := reconcile.Run(ctx, now, w, local, providers)
	if *save {
		path, err := reconcile.Save(*dataDir, snap)
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "saved", usage.Tilde(path))
	}
	switch {
	case *rows:
		enc := json.NewEncoder(os.Stdout)
		for _, r := range snap.Rows() {
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
	case *asJSON:
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snap)
	default:
		printReconcile(os.Stdout, snap)
	}
	return nil
}

func buildProviders(names []string, o sources.Options, config string, projects []string) ([]reconcile.Provider, error) {
	var out []reconcile.Provider
	for _, n := range names {
		switch n {
		case "copilot":
			out = append(out, reconcile.Copilot{Run: billing.Command})
		case "azure":
			cfg, warn := billing.LoadConfig(config)
			if warn != "" {
				fmt.Fprintln(os.Stderr, "ai-usage: billing config:", warn)
			}
			var accts []billing.Account
			for _, a := range cfg.Accounts {
				if a.Provider == "azure" {
					accts = append(accts, a)
				}
			}
			if len(accts) == 0 {
				if eps := sources.FoundryEndpoints(o); len(eps) > 0 {
					accts = []billing.Account{{Provider: "azure", Endpoints: eps}}
				}
			}
			out = append(out, reconcile.Azure{Run: billing.Command, Accounts: accts})
		case "gemini":
			gw := ""
			if p := usage.ExpandHome(o.GatewayLog); p != "" {
				if _, err := os.Stat(p); err != nil {
					gw = usage.Tilde(p)
				}
			}
			out = append(out, reconcile.Gemini{Run: billing.Command, Projects: projects, GatewayLog: gw})
		case "m365":
			out = append(out, m365Provider(o))
		case "unreachable":
			out = append(out, reconcile.Unreachable{})
		default:
			return nil, fmt.Errorf("unknown provider %q (want %s)", n, strings.Join(allProviders, ","))
		}
	}
	return out, nil
}

func m365Provider(o sources.Options) reconcile.Provider {
	azPath, err := exec.LookPath("az")
	if err != nil {
		azPath = "az"
	}
	return reconcile.M365{
		Client: &m365.Client{Tokens: token.NewAzCLI(azPath, m365.Scope, "")},
		Store:  usage.ExpandHome(o.M365Store),
		UPN: func(ctx context.Context) (string, error) {
			b, err := billing.Command(ctx, azPath, "account", "show", "--query", "user.name", "-o", "tsv")
			if err != nil {
				return "", err
			}
			if s := strings.TrimSpace(string(b)); s != "" {
				return s, nil
			}
			return "", errors.New("the Azure CLI is not signed in")
		},
	}
}

func printReconcile(out io.Writer, s reconcile.Snapshot) {
	fmt.Fprintf(out, "Provider reconciliation, UTC days %s to %s\n\n", s.WindowStart, s.WindowEnd)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tPROFILE\tLOGIN\tSTATUS\tMETRIC\tMODEL\tLOCAL\tPROVIDER\tDIFF\tREL")
	for _, r := range s.Results {
		if len(r.Metrics) == 0 {
			local := "—"
			if r.LocalTokens > 0 {
				local = fmt.Sprintf("%d tokens", r.LocalTokens)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t\t\t%s\t—\t\t\n", r.Source, r.Profile, r.Login, r.Status(), local)
			continue
		}
		for _, m := range r.Metrics {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%.1f%%\n", r.Source, r.Profile, r.Login, r.Status(),
				m.Name, m.Model, num(m.Name, m.Collected), num(m.Name, m.Truth), num(m.Name, m.Collected-m.Truth), m.RelError()*100)
		}
	}
	_ = tw.Flush()
	fmt.Fprintln(out)
	for _, r := range s.Results {
		if r.Message == "" && r.Fix == "" {
			continue
		}
		fmt.Fprintf(out, "%s: %s\n", r.Source, r.Message)
		if r.Fix != "" {
			fmt.Fprintf(out, "  fix: %s\n", r.Fix)
		}
	}
}

func num(metric string, v float64) string {
	if metric == reconcile.MetricCost {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("%.0f", v)
}
