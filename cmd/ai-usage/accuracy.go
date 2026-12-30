package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"ai-usage/internal/accuracy"
)

func runAccuracy(args []string) error {
	fs := flag.NewFlagSet("accuracy", flag.ContinueOnError)
	days := fs.Int("days", 30, "complete local calendar days")
	until := fs.String("end", time.Now().Format(time.DateOnly), "exclusive local date YYYY-MM-DD")
	daily := fs.Bool("daily", false, "break model rows down by day")
	machine := fs.Bool("json", false, "write a JSON array")
	table := fs.Bool("print", false, "print a table (default)")
	bill := fs.String("bill", "", "compare saved cost JSON for one UTC calendar month")
	opts := sourceFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	end, err := time.ParseInLocation(time.DateOnly, *until, time.Local)
	if err != nil || *days < 1 || *days > 36500 || fs.NArg() != 0 || *machine && *table {
		return errors.New("expected positive -days up to 36500, -end YYYY-MM-DD and one output format")
	}
	start := end.AddDate(0, 0, -*days)
	rows, notes, err := accuracy.Run(opts(), start, end, *daily)
	if err != nil {
		return err
	}
	if *bill != "" {
		row, err := accuracy.Bill(*bill, start, end, rows)
		if err != nil {
			return err
		}
		rows = append(rows, row)
		notes = append(notes, "bill_gap compares API equivalent against net charges, including any scope or allowance differences")
	}
	for _, s := range notes {
		fmt.Fprintln(os.Stderr, s)
	}
	if *machine {
		return json.NewEncoder(os.Stdout).Encode(rows)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SOURCE\tPROFILE\tMODEL\tSTART\tEND\tMETRIC\tTRUTH\tCOLLECTED\tABS ERROR\tREL ERROR")
	for _, r := range rows {
		rel := "—"
		if r.Relative != nil {
			rel = fmt.Sprintf("%.5f%%", 100**r.Relative)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%.10g\t%.10g\t%.10g\t%s\n", r.Source, r.Profile, r.Model, r.Start, r.End, r.Metric, r.Truth, r.Collected, r.Absolute, rel)
	}
	return w.Flush()
}
