package app

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func init() {
	commands["history"] = command{"Show what changed over a time window: forge history --since 24h", runHistory}
}

// parseSince accepts Go durations plus a day suffix: 90m, 24h, 7d.
func parseSince(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid duration %q (examples: 90m, 24h, 7d)", s)
	}
	return d, nil
}

func runHistory(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "history")
	asJSON := fs.Bool("json", false, "print JSON")
	sinceFlag := fs.String("since", "24h", "window length, e.g. 90m, 24h, 7d")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	since, err := parseSince(*sinceFlag)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge history:", err)
		return ExitUsage
	}
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge history:", err)
		return ExitFailure
	}
	st, err := store.Open(ctx, paths.Database)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge history: opening database:", err)
		return ExitFailure
	}
	defer st.Close()

	now := time.Now()
	h, err := st.History(ctx, now.Add(-since), now)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge history:", err)
		return ExitFailure
	}
	if *asJSON {
		if err := output.JSON(env.Stdout, "history", h); err != nil {
			return ExitFailure
		}
		return ExitOK
	}
	printHistory(env.Stdout, h, *sinceFlag)
	return ExitOK
}

func printHistory(w io.Writer, h store.History, window string) {
	n := len(h.Snapshots)
	fmt.Fprintf(w, "Last %s: %d snapshot(s)", window, n)
	if n > 0 {
		fmt.Fprintf(w, ", %s to %s", h.Snapshots[0].TakenAt.Format("Jan 2 15:04"), h.Snapshots[n-1].TakenAt.Format("Jan 2 15:04"))
	}
	fmt.Fprintln(w)
	if n == 0 {
		fmt.Fprintln(w, "\nNo snapshots in this window. Snapshots are recorded whenever you run a Forge command.")
		return
	}
	fmt.Fprintf(w, "Largest gap without a snapshot: %s. Changes inside gaps are not visible.\n", fmtDuration(h.LargestGap))

	section := func(title string, c store.Comparison) {
		fmt.Fprintf(w, "\n%s", title)
		if c.From == nil {
			fmt.Fprintln(w, ": fewer than two snapshots with this data")
			return
		}
		fmt.Fprintf(w, " (%s → %s)\n", c.From.TakenAt.Format("Jan 2 15:04"), c.To.TakenAt.Format("Jan 2 15:04"))
		if len(c.Changes) == 0 {
			fmt.Fprintln(w, "  no changes")
			return
		}
		tw := table(w)
		for _, ch := range c.Changes {
			switch ch.Kind {
			case "added":
				fmt.Fprintf(tw, "  + %s\t%s\n", ch.Entity, ch.After)
			case "removed":
				fmt.Fprintf(tw, "  - %s\t%s\n", ch.Entity, ch.Before)
			default:
				fmt.Fprintf(tw, "  ~ %s\t%s → %s\n", ch.Entity, ch.Before, ch.After)
			}
		}
		tw.Flush()
	}
	section("Findings", h.Findings)
	section("Containers", h.Containers)
	section("Listening TCP ports", h.Ports)

	if len(h.Measures) > 0 {
		fmt.Fprintln(w, "\nResources")
		tw := table(w)
		for _, m := range h.Measures {
			delta := m.After - m.Before
			sign := "+"
			if delta < 0 {
				sign, delta = "-", -delta
			}
			fmt.Fprintf(tw, "  %s\t%s → %s\t(%s%s)\n", platform.RedactHome(m.Name), humanBytes(m.Before), humanBytes(m.After), sign, humanBytes(delta))
		}
		tw.Flush()
	}
}

func fmtDuration(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return d.Round(time.Second).String()
	}
}
