package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"ai-usage/internal/fep/token"
	"ai-usage/internal/m365"
	"ai-usage/internal/paths"
	"ai-usage/internal/usage"
)

func runM365Sync(args []string) error {
	fs := flag.NewFlagSet("m365-sync", flag.ContinueOnError)
	store := fs.String("store", usage.Tilde(paths.M365Store()), "store file to update")
	upn := fs.String("upn", "", "your user principal name (default: the Azure CLI's signed-in user)")
	tenant := fs.String("tenant", "", "Entra tenant id (default: the Azure CLI's current tenant)")
	az := fs.String("az", "az", "Azure CLI binary")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	azPath, err := exec.LookPath(*az)
	if err != nil {
		return fmt.Errorf("azure cli not found (%w); install it and run `az login`", err)
	}
	if *upn == "" {
		out, err := exec.CommandContext(ctx, azPath, "account", "show", "--query", "user.name", "-o", "tsv").Output()
		if err != nil {
			return fmt.Errorf("az account show: %w; run `az login` or pass -upn", err)
		}
		*upn = strings.TrimSpace(string(out))
		if *upn == "" {
			return errors.New("az account show returned no user; pass -upn")
		}
	}
	path := usage.ExpandHome(*store)
	s, lerr := m365.Load(path)
	if lerr != nil {
		return lerr
	}
	c := &m365.Client{Tokens: token.NewAzCLI(azPath, m365.Scope, *tenant)}
	from := ""
	if strings.EqualFold(s.UPN, *upn) {
		from = s.Latest()
	}
	now := time.Now()
	days, err := c.SyncFrom(ctx, *upn, now, from)
	if len(days) > 0 {
		s.Merge(*upn, days)
	}
	recordSync(&s, *upn, now, err)
	if serr := s.Save(path); serr != nil {
		return serr
	}
	if err != nil && len(days) == 0 {
		return err
	}
	var actions int64
	for _, d := range days {
		actions += d.Actions
	}
	fmt.Fprintf(os.Stderr, "m365-sync: %d days, %d Copilot actions for %s -> %s (%d days stored)\n",
		len(days), actions, *upn, usage.Tilde(path), len(s.Days))
	return err
}

func recordSync(s *m365.Store, upn string, now time.Time, err error) {
	if s.UPN == "" {
		s.UPN = upn
	}
	if err != nil {
		s.LastError = err.Error()
		return
	}
	s.Synced, s.LastError = now.UTC(), ""
}
