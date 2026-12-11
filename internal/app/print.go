package app

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/report"
)

// unknownMark is shown in tables for values Forge could not observe.
const unknownMark = "?"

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

func printProcesses(w io.Writer, title string, ps []report.ProcessView) {
	fmt.Fprintf(w, "\n%s\n", title)
	tw := table(w)
	fmt.Fprintln(tw, "  PID\tNAME\tCPU\tMEMORY\tUSER\tWORKING DIR")
	for _, p := range ps {
		fmt.Fprintf(tw, "  %d\t%s\t%s\t%s\t%s\t%s\n", p.PID, truncate(p.Name, 28), fmtPct(p.CPUPercent),
			fmtBytesPtr(p.RSSBytes), p.User, truncate(fmtPath(p.Cwd), 48))
	}
	tw.Flush()
}

func printListeners(w io.Writer, ls []report.ListenerView) {
	tw := table(w)
	fmt.Fprintln(tw, "  PROTO\tADDRESS\tPORT\tPID\tPROCESS\tUSER")
	for _, l := range ls {
		name := truncate(strOr(l.ProcessName, unknownMark), 28)
		if l.PID == nil {
			name = "unknown (permission)"
		}
		if l.Container != nil {
			name += " → container " + *l.Container
		}
		fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\t%s\t%s\n", l.Protocol, l.Address, l.Port, fmtPID(l.PID), name, strOr(l.User, unknownMark))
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

func printContainers(w io.Writer, cs []domain.Container) {
	tw := table(w)
	fmt.Fprintln(tw, "  NAME\tSTATE\tHEALTH\tPORTS\tIMAGE\tCOMPOSE")
	for _, c := range cs {
		health := "-"
		if c.Health != nil {
			health = *c.Health
		}
		compose := "-"
		if c.ComposeProject != "" {
			compose = c.ComposeProject + "/" + c.ComposeService
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\n", truncate(c.Name, 28), c.State, health, fmtBindings(c.Ports), truncate(c.Image, 32), compose)
	}
	tw.Flush()
}

// fmtBindings shows each host port once, e.g. "8080->80/tcp, 127.0.0.1:6379->6379/tcp".
func fmtBindings(ps []domain.PortBinding) string {
	if len(ps) == 0 {
		return "-"
	}
	seen := map[string]bool{}
	var parts []string
	for _, p := range ps {
		host := fmt.Sprint(p.HostPort)
		if p.HostIP != "" && p.HostIP != "0.0.0.0" && p.HostIP != "::" {
			host = p.HostIP + ":" + host
		}
		s := fmt.Sprintf("%s->%d/%s", host, p.ContainerPort, p.Protocol)
		if !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ", ")
}

// fmtLinked summarizes linked processes, e.g. "node, esbuild (5 total)".
func fmtLinked(ps []report.LinkedProcess) string {
	if len(ps) == 0 {
		return "-"
	}
	seen := map[string]bool{}
	var names []string
	for _, p := range ps {
		if !seen[p.Name] {
			seen[p.Name] = true
			names = append(names, p.Name)
		}
	}
	s := strings.Join(names[:min(len(names), 3)], ", ")
	if len(ps) > 3 {
		s += fmt.Sprintf(" (%d total)", len(ps))
	}
	return truncate(s, 40)
}

func fmtInts(xs []int) string {
	if len(xs) == 0 {
		return "-"
	}
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = fmt.Sprint(x)
	}
	return strings.Join(parts, " ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func pressure(p *int) string {
	if p == nil {
		return ""
	}
	switch *p {
	case 0, 1:
		return " (memory pressure normal)"
	case 2:
		return " (memory pressure: warning)"
	default:
		return " (memory pressure: critical)"
	}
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
