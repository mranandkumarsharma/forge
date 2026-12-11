package app

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/platform"
)

// unknownMark is shown in tables for values Forge could not observe.
const unknownMark = "?"

// ProcessView is a process plus its owner's display name.
type ProcessView struct {
	domain.Process
	User string `json:"user"`
}

// ListenerView is a listener joined to its owning process.
type ListenerView struct {
	domain.Listener
	ProcessName *string    `json:"process_name"`
	User        *string    `json:"user"`
	StartTime   *time.Time `json:"process_start_time"`
}

func processViews(ps []domain.Process, names userNames) []ProcessView {
	out := make([]ProcessView, len(ps))
	for i, p := range ps {
		out[i] = ProcessView{Process: p, User: names.name(p.UID, p.Own)}
	}
	return out
}

func listenerViews(ls []domain.Listener, procs map[int]domain.Process, names userNames) []ListenerView {
	out := make([]ListenerView, 0, len(ls))
	for _, l := range ls {
		v := ListenerView{Listener: l}
		if l.PID != nil {
			if p, ok := procs[*l.PID]; ok {
				name, user, start := p.Name, names.name(p.UID, p.Own), p.StartTime
				v.ProcessName, v.User, v.StartTime = &name, &user, &start
			}
		}
		out = append(out, v)
	}
	return out
}

// topBy returns up to n processes with a known value, highest first.
func topBy(ps []ProcessView, n int, val func(ProcessView) (float64, bool)) []ProcessView {
	var known []ProcessView
	for _, p := range ps {
		if _, ok := val(p); ok {
			known = append(known, p)
		}
	}
	sort.SliceStable(known, func(i, j int) bool {
		a, _ := val(known[i])
		b, _ := val(known[j])
		return a > b
	})
	if len(known) > n {
		known = known[:n]
	}
	return known
}

func byCPU(p ProcessView) (float64, bool) {
	if p.CPUPercent == nil {
		return 0, false
	}
	return *p.CPUPercent, true
}

func byRSS(p ProcessView) (float64, bool) {
	if p.RSSBytes == nil {
		return 0, false
	}
	return float64(*p.RSSBytes), true
}

func table(w io.Writer) *tabwriter.Writer { return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0) }

func fmtPct(p *float64) string {
	if p == nil {
		return unknownMark
	}
	return fmt.Sprintf("%.1f%%", *p)
}

func fmtBytesPtr(p *uint64) string {
	if p == nil {
		return unknownMark
	}
	return humanBytes(int64(*p))
}

func fmtPath(p *string) string {
	if p == nil {
		return unknownMark
	}
	return platform.RedactHome(*p)
}

func fmtPID(p *int) string {
	if p == nil {
		return unknownMark
	}
	return fmt.Sprint(*p)
}

func strOr(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

func printProcesses(w io.Writer, title string, ps []ProcessView) {
	fmt.Fprintf(w, "\n%s\n", title)
	tw := table(w)
	fmt.Fprintln(tw, "  PID\tNAME\tCPU\tMEMORY\tUSER\tWORKING DIR")
	for _, p := range ps {
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\n", p.PID, truncate(p.Name, 28), fmtPct(p.CPUPercent),
			fmtBytesPtr(p.RSSBytes), p.User, truncate(fmtPath(p.Cwd), 48))
	}
	tw.Flush()
}

func printListeners(w io.Writer, ls []ListenerView) {
	tw := table(w)
	fmt.Fprintln(tw, "  PROTO\tADDRESS\tPORT\tPID\tPROCESS\tUSER")
	for _, l := range ls {
		name := strOr(l.ProcessName, unknownMark)
		if l.PID == nil {
			name = "unknown (permission)"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\t%s\t%s\n", l.Protocol, l.Address, l.Port, fmtPID(l.PID),
			truncate(name, 28), strOr(l.User, unknownMark))
	}
	tw.Flush()
}

func printFilesystems(w io.Writer, fs []domain.Filesystem) {
	tw := table(w)
	fmt.Fprintln(tw, "  MOUNT\tTYPE\tSIZE\tUSED\tAVAILABLE\tUSE%")
	for _, f := range fs {
		pct := unknownMark
		if f.TotalBytes > 0 {
			pct = fmt.Sprintf("%.0f%%", float64(f.UsedBytes)/float64(f.TotalBytes)*100)
		}
		ro := ""
		if f.ReadOnly {
			ro = " (read-only)"
		}
		fmt.Fprintf(tw, "  %s%s\t%s\t%s\t%s\t%s\t%s\n", f.MountPoint, ro, f.Type, humanBytes(int64(f.TotalBytes)),
			humanBytes(int64(f.UsedBytes)), humanBytes(int64(f.AvailableBytes)), pct)
	}
	tw.Flush()
}

// printRuns lists collector problems. Healthy collectors are not shown.
func printRuns(w io.Writer, runs []domain.CollectorRun) {
	var lines []string
	for _, r := range runs {
		switch r.Status {
		case domain.RunFailed:
			lines = append(lines, fmt.Sprintf("  %s: failed (%s): %s", r.Collector, r.FailKind, firstLine(r.Error)))
		case domain.RunPartial:
			for _, wn := range r.Warnings {
				lines = append(lines, fmt.Sprintf("  %s: %s", r.Collector, wn.Message))
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(w, "\nLimitations")
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
