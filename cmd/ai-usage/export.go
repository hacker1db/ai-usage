package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"ai-usage/internal/fleet"
	"ai-usage/internal/paths"
	"ai-usage/internal/snapshot"
)

func runExport(args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	days := fs.Int("days", 35, "history to export in days (2-400)")
	dataDir := fs.String("data-dir", paths.DataDir(), "history folder (read-only here)")
	opts := sourceFlags(fs)
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	c := snapshot.New(snapshot.Options{Days: *days, Sources: opts(), HistoryPath: paths.HistoryFile(*dataDir),
		ReadOnly: true, Logger: slog.New(slog.DiscardHandler)})
	c.Refresh()
	snap, _, _, err := c.Current()
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(fleet.NewExport(snap.Meta.Machine, snap.Rows, time.Now()))
}
