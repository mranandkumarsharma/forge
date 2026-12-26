// Package tui implements `forge top`, a live, read-only terminal dashboard.
//
// It renders the same documents as the CLI (internal/report) from the shared
// live collection service, so it never computes anything the CLI cannot show.
package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/report"
)

// Source provides live results; *live.Service implements it.
type Source interface {
	Current(ctx context.Context) (live.Result, error)
}

type tab int

const (
	tabOverview tab = iota
	tabProcesses
	tabPorts
	tabContainers
	tabProjects
	tabFindings
	tabCount
)

var tabNames = [...]string{"Overview", "Processes", "Ports", "Containers", "Projects", "Findings"}

type procSort int

const (
	sortCPU procSort = iota
	sortMem
	sortPID
	sortName
	sortCount
)

var sortNames = [...]string{"cpu", "memory", "pid", "name"}

// Model is the Bubble Tea model for forge top.
type Model struct {
	src      Source
	interval time.Duration
	version  string

	width, height int
	tab           tab
	cursor        [tabCount]int
	sort          procSort
	filter        string
	editing       bool   // typing a filter
	draft         string // filter being typed
	detail        bool   // showing a finding's evidence

	res     *live.Result
	err     error
	updated time.Time
	loading bool
	ticks   int // number of the timer that counts

	opts  Options
	modal modal
	logs  *logPane // open log view, if any
	note  string   // one-line status after an open, shown in the title bar
}

// New returns a model that refreshes every interval. Pass Options with an
// Actor to enable actions; without one, forge top is view-only.
func New(src Source, interval time.Duration, version string, opts ...Options) Model {
	m := Model{src: src, interval: interval, version: version, width: 100, height: 30, loading: true}
	if len(opts) > 0 {
		m.opts = opts[0]
	}
	return m
}

type resultMsg struct {
	res live.Result
	err error
}

type tickMsg struct{ n int } // n tells the latest timer from older ones

func (m Model) fetch() tea.Cmd {
	src := m.src
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		r, err := src.Current(ctx)
		return resultMsg{r, err}
	}
}

func (m Model) tick() tea.Cmd {
	n := m.ticks
	return tea.Tick(m.interval, func(time.Time) tea.Msg { return tickMsg{n} })
}

// Init starts the first collection.
func (m Model) Init() tea.Cmd { return m.fetch() }

// Update handles input and data.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case resultMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
		} else {
			r := msg.res
			m.res, m.err, m.updated = &r, nil, time.Now()
		}
		m.ticks++ // a manual refresh replaces the timer that was running
		return m, m.tick()
	case tickMsg:
		if msg.n != m.ticks {
			return m, nil
		}
		m.loading = true
		return m, tea.Batch(m.fetch(), m.loadLogs())
	case logsMsg:
		if m.logs != nil && m.logs.target == msg.target {
			m.logs.text, m.logs.err, m.logs.loaded = msg.text, msg.err, true
		}
		return m, nil
	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if m.modal.kind == modalRunning {
				m.modal.stop() // the result shows how far it got
				return m, nil
			}
			return m, tea.Quit
		}
		if m.modal.kind != modalNone {
			return m.modalKey(msg.String())
		}
		if m.logs != nil {
			return m.logPaneKey(msg.String())
		}
		return m.key(msg)
	case previewMsg:
		if msg.err != nil {
			m.modal = modal{kind: modalError, text: strings.TrimPrefix(msg.err.Error(), "refused: ")}
		} else {
			m.modal = modal{kind: modalConfirm, plan: msg.plan}
		}
		return m, nil
	case executedMsg:
		if msg.err != nil {
			m.modal = modal{kind: modalError, text: msg.err.Error()}
		} else {
			m.modal = modal{kind: modalDone, result: msg.res}
		}
		return m, m.afterChange()
	case openedMsg:
		m.note = msg.note
		return m, nil
	}
	return m, nil
}

func (m Model) key(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.editing {
		switch k.String() {
		case "enter":
			m.filter, m.editing = m.draft, false
			m.cursor[m.tab] = 0
		case "esc":
			m.editing = false
		case "backspace":
			if r := []rune(m.draft); len(r) > 0 {
				m.draft = string(r[:len(r)-1])
			}
		default:
			m.draft += k.Text // printable input; empty for other special keys
		}
		return m, nil
	}
	if mm, cmd, ok := m.actionKey(k.String()); ok {
		return mm, cmd
	}
	switch k.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "esc":
		if m.detail {
			m.detail = false
		} else {
			m.filter = ""
		}
	case "tab", "right", "l":
		m.tab, m.detail = (m.tab+1)%tabCount, false
	case "shift+tab", "left", "h":
		m.tab, m.detail = (m.tab+tabCount-1)%tabCount, false
	case "1", "2", "3", "4", "5", "6":
		m.tab, m.detail = tab(k.String()[0]-'1'), false
	case "down", "j":
		if m.cursor[m.tab] < m.rowCount()-1 {
			m.cursor[m.tab]++
		}
	case "up", "k":
		if m.cursor[m.tab] > 0 {
			m.cursor[m.tab]--
		}
	case "g", "home":
		m.cursor[m.tab] = 0
	case "G", "end":
		m.cursor[m.tab] = max(m.rowCount()-1, 0)
	case "s":
		if m.tab == tabProcesses {
			m.sort = (m.sort + 1) % sortCount
		}
	case "/":
		m.editing, m.draft = true, m.filter
	case "enter":
		if m.tab == tabFindings && m.rowCount() > 0 {
			m.detail = true
		}
	case "r":
		if !m.loading {
			m.loading = true
			return m, m.fetch()
		}
	}
	return m, nil
}

// ---- data shaped for each tab ----

func (m Model) processes() []report.ProcessView {
	if m.res == nil {
		return nil
	}
	rows := report.BuildProcesses(m.res.Snap, m.res.Graph, 0).Processes
	f := strings.ToLower(m.filter)
	var out []report.ProcessView
	for _, r := range rows {
		if f == "" || strings.Contains(strings.ToLower(r.Name), f) || strings.Contains(fmt.Sprint(r.PID), f) {
			out = append(out, r.ProcessView)
		}
	}
	less := map[procSort]func(a, b report.ProcessView) bool{
		sortCPU:  func(a, b report.ProcessView) bool { return val(a.CPUPercent) > val(b.CPUPercent) },
		sortMem:  func(a, b report.ProcessView) bool { return uval(a.RSSBytes) > uval(b.RSSBytes) },
		sortPID:  func(a, b report.ProcessView) bool { return a.PID < b.PID },
		sortName: func(a, b report.ProcessView) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) },
	}[m.sort]
	sort.SliceStable(out, func(i, j int) bool { return less(out[i], out[j]) })
	return out
}

func (m Model) ports() []report.ListenerView {
	if m.res == nil {
		return nil
	}
	ls := report.BuildPorts(m.res.Snap, &m.res.Graph, 0, false, 0).Listeners
	f := strings.ToLower(m.filter)
	out := ls[:0:0]
	for _, l := range ls {
		if f == "" || strings.Contains(fmt.Sprint(l.Port), f) || strings.Contains(strings.ToLower(deref(l.ProcessName)), f) {
			out = append(out, l)
		}
	}
	return out
}

func (m Model) containers() []domain.Container {
	if m.res == nil || m.res.Snap.Docker == nil {
		return nil
	}
	f := strings.ToLower(m.filter)
	var out []domain.Container
	for _, c := range m.res.Snap.Docker.Containers {
		if f == "" || strings.Contains(strings.ToLower(c.Name+" "+c.Image), f) {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) projects() []report.ProjectView {
	if m.res == nil {
		return nil
	}
	ps := report.BuildProjects(m.res.Snap, m.res.Graph, 0, nil, m.filter == "").Projects
	if m.filter == "" {
		return ps // active projects only, unless filtering
	}
	f := strings.ToLower(m.filter)
	out := ps[:0:0]
	for _, p := range ps {
		if strings.Contains(strings.ToLower(p.Root), f) {
			out = append(out, p)
		}
	}
	return out
}

func (m Model) findings() []domain.Finding {
	if m.res == nil {
		return nil
	}
	return m.res.Snap.Findings
}

func (m Model) rowCount() int {
	switch m.tab {
	case tabProcesses:
		return len(m.processes())
	case tabPorts:
		return len(m.ports())
	case tabContainers:
		return len(m.containers())
	case tabProjects:
		return len(m.projects())
	case tabFindings:
		return len(m.findings())
	}
	return 0
}

// ---- rendering ----

var (
	styleBar      = lipgloss.NewStyle().Reverse(true)
	styleTabOn    = lipgloss.NewStyle().Bold(true).Underline(true)
	styleDim      = lipgloss.NewStyle().Faint(true)
	styleSelected = lipgloss.NewStyle().Reverse(true)
	styleHeader   = lipgloss.NewStyle().Bold(true)
	severityStyle = map[domain.Severity]lipgloss.Style{
		domain.SeverityError:   lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true),
		domain.SeverityWarning: lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true),
		domain.SeverityInfo:    lipgloss.NewStyle().Foreground(lipgloss.Color("6")),
	}
)

// View renders the screen in the alternate screen buffer.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "forge top"
	return v
}

func (m Model) render() string {
	var b strings.Builder
	b.WriteString(m.titleBar() + "\n")
	b.WriteString(m.tabBar() + "\n\n")
	body := m.body()
	bodyHeight := max(m.height-5, 3)
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) > bodyHeight {
		lines = lines[:bodyHeight]
	}
	b.WriteString(strings.Join(lines, "\n"))
	for i := len(lines); i < bodyHeight; i++ {
		b.WriteString("\n")
	}
	b.WriteString("\n" + m.helpBar())
	return b.String()
}

func (m Model) titleBar() string {
	status := "collecting…"
	if m.res != nil {
		status = "updated " + m.updated.Format("15:04:05")
		if m.loading {
			status += " · refreshing"
		}
	}
	if m.err != nil {
		status = "error: " + firstLine(m.err.Error())
	}
	left := " forge top " + m.version
	mode := " · read-only "
	if m.opts.Actor != nil {
		mode = " · actions confirm first "
	}
	if m.note != "" {
		status = m.note + " · " + status
	}
	right := status + mode
	pad := max(m.width-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return styleBar.Render(left + strings.Repeat(" ", pad) + right)
}

func (m Model) tabBar() string {
	var parts []string
	for i, n := range tabNames {
		label := fmt.Sprintf("%d %s", i+1, n)
		if tab(i) == tabFindings && m.res != nil {
			label += fmt.Sprintf(" (%d)", len(m.res.Snap.Findings))
		}
		if tab(i) == m.tab {
			parts = append(parts, styleTabOn.Render(label))
		} else {
			parts = append(parts, styleDim.Render(label))
		}
	}
	return " " + strings.Join(parts, "   ")
}

func (m Model) helpBar() string {
	if m.editing {
		return styleBar.Render(" filter: " + m.draft + "█  (enter apply · esc cancel)")
	}
	if m.modal.kind == modalConfirm {
		return styleBar.Render(" y confirm · n cancel")
	}
	if m.modal.kind == modalNone && m.logs != nil {
		follow := "following"
		if m.logs.fromEnd > 0 {
			follow = fmt.Sprintf("%d lines up · G follow", m.logs.fromEnd)
		}
		return styleDim.Render(" esc close · ↑↓ scroll · b/space page · g top · r reload · " + follow)
	}
	h := " q quit · tab/1-6 switch · ↑↓ move · / filter · r refresh" + m.actionHelp() + m.logHelp()
	switch {
	case m.tab == tabProcesses:
		h += " · s sort (" + sortNames[m.sort] + ")"
	case m.tab == tabFindings && !m.detail:
		h += " · enter evidence"
	case m.detail:
		h += " · esc back"
	}
	if m.filter != "" {
		h += " · filter \"" + m.filter + "\" (esc clears)"
	}
	return styleDim.Render(h)
}

func (m Model) body() string {
	if m.modal.kind != modalNone {
		return m.viewModal()
	}
	if m.logs != nil {
		return m.viewLogs()
	}
	if m.res == nil {
		if m.err != nil {
			return "  Collection failed: " + m.err.Error()
		}
		return "  Collecting… (the first sample takes about a second)"
	}
	switch m.tab {
	case tabProcesses:
		return m.viewProcesses()
	case tabPorts:
		return m.viewPorts()
	case tabContainers:
		return m.viewContainers()
	case tabProjects:
		return m.viewProjects()
	case tabFindings:
		if m.detail {
			return m.viewFinding()
		}
		return m.viewFindings()
	}
	return m.viewOverview()
}

func (m Model) viewOverview() string {
	snap := m.res.Snap
	var b strings.Builder
	if h := snap.Host; h != nil {
		fmt.Fprintf(&b, "  Host     macOS %s (%s), %d CPUs\n", h.OSVersion, h.Arch, h.CPUCount)
		fmt.Fprintf(&b, "  CPU      %s %s\n", bar(val(h.CPUPercent), 100, 30), pct(h.CPUPercent))
		if h.MemAvailable != nil && h.MemTotal > 0 {
			used := float64(h.MemTotal - *h.MemAvailable)
			fmt.Fprintf(&b, "  Memory   %s %s used of %s\n", bar(used, float64(h.MemTotal), 30), bytes(uint64(used)), bytes(h.MemTotal))
		}
	}
	for _, f := range snap.Filesystems {
		if f.ReadOnly || f.TotalBytes == 0 {
			continue
		}
		fmt.Fprintf(&b, "  Disk     %s %s free on %s\n", bar(float64(f.UsedBytes), float64(f.TotalBytes), 30), bytes(f.AvailableBytes), f.MountPoint)
	}
	running := 0
	if snap.Docker != nil {
		running = len(report.RunningOnly(snap.Docker.Containers))
	}
	active := len(report.BuildProjects(snap, m.res.Graph, 0, nil, true).Projects)
	fmt.Fprintf(&b, "\n  %d processes · %d listening ports · %d running containers · %d active projects\n",
		len(snap.Processes), countTCP(snap.Listeners), running, active)

	b.WriteString("\n" + styleHeader.Render("  Findings") + "\n")
	if len(snap.Findings) == 0 {
		b.WriteString("  No problems found.\n")
	}
	for i, f := range snap.Findings {
		if i == 5 {
			fmt.Fprintf(&b, "  … %d more (tab 6)\n", len(snap.Findings)-5)
			break
		}
		fmt.Fprintf(&b, "  %s %s\n", severityStyle[f.Severity].Render(fmt.Sprintf("%-7s", strings.ToUpper(string(f.Severity)))), f.Title)
	}

	b.WriteString("\n" + styleHeader.Render("  Top CPU") + "\n")
	rep := report.BuildInspect(snap, &m.res.Graph, 0, 5)
	for _, p := range rep.TopCPU {
		fmt.Fprintf(&b, "  %-7d %-28s %7s %10s\n", p.PID, trunc(p.Name, 28), pct(p.CPUPercent), bytesPtr(p.RSSBytes))
	}
	if lim := limitations(snap.Runs); lim != "" {
		b.WriteString("\n" + styleDim.Render(lim) + "\n")
	}
	return b.String()
}

// table renders rows with a header, keeping the cursor visible.
func (m Model) table(header string, rows []string) string {
	var b strings.Builder
	b.WriteString(styleHeader.Render(header) + "\n")
	if len(rows) == 0 {
		if m.filter != "" {
			return b.String() + "  (no rows match the filter)\n"
		}
		return b.String() + "  (none)\n"
	}
	visible := max(m.height-7, 1)
	cur := min(m.cursor[m.tab], len(rows)-1)
	start := 0
	if cur >= visible {
		start = cur - visible + 1
	}
	end := min(start+visible, len(rows))
	for i := start; i < end; i++ {
		line := trunc(rows[i], max(m.width-1, 10))
		if i == cur {
			line = styleSelected.Render(padRight(line, m.width-1))
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

func (m Model) viewProcesses() string {
	ps := m.processes()
	rows := make([]string, len(ps))
	for i, p := range ps {
		rows[i] = fmt.Sprintf("  %-7d %-28s %7s %10s  %-10s %s", p.PID, trunc(p.Name, 28), pct(p.CPUPercent), bytesPtr(p.RSSBytes), trunc(p.User, 10), path(p.Cwd))
	}
	return m.table(fmt.Sprintf("  %-7s %-28s %7s %10s  %-10s %s", "PID", "NAME", "CPU", "MEMORY", "USER", "WORKING DIR"), rows)
}

func (m Model) viewPorts() string {
	ls := m.ports()
	rows := make([]string, len(ls))
	for i, l := range ls {
		owner := deref(l.ProcessName)
		if l.PID == nil {
			owner = "unknown (permission)"
		}
		if l.Container != nil {
			owner += " → container " + *l.Container
		}
		pid := "?"
		if l.PID != nil {
			pid = fmt.Sprint(*l.PID)
		}
		rows[i] = fmt.Sprintf("  %-6d %-16s %-7s %-34s %s", l.Port, trunc(l.Address, 16), pid, trunc(owner, 34), deref(l.User))
	}
	return m.table(fmt.Sprintf("  %-6s %-16s %-7s %-34s %s", "PORT", "ADDRESS", "PID", "PROCESS", "USER"), rows)
}

func (m Model) viewContainers() string {
	if m.res.Snap.Docker == nil {
		return "  Docker is not available.\n" + styleDim.Render(limitations(m.res.Snap.Runs))
	}
	cs := m.containers()
	rows := make([]string, len(cs))
	for i, c := range cs {
		health := "-"
		if c.Health != nil {
			health = *c.Health
		}
		var ports []string
		for _, p := range c.Ports {
			ports = append(ports, fmt.Sprintf("%d->%d", p.HostPort, p.ContainerPort))
		}
		rows[i] = fmt.Sprintf("  %-26s %-10s %-10s %-18s %s", trunc(c.Name, 26), c.State, health, trunc(strings.Join(dedupe(ports), ","), 18), trunc(c.Image, 30))
	}
	return m.table(fmt.Sprintf("  %-26s %-10s %-10s %-18s %s", "NAME", "STATE", "HEALTH", "PORTS", "IMAGE"), rows)
}

func (m Model) viewProjects() string {
	ps := m.projects()
	rows := make([]string, len(ps))
	for i, p := range ps {
		var names []string
		seen := map[string]bool{}
		for _, lp := range p.Processes {
			if !seen[lp.Name] {
				seen[lp.Name] = true
				names = append(names, lp.Name)
			}
		}
		var ports []string
		for _, port := range p.Ports {
			ports = append(ports, fmt.Sprint(port))
		}
		rows[i] = fmt.Sprintf("  %-40s %-24s %-14s %s", trunc(platform.RedactHome(p.Root), 40), trunc(orDash(strings.Join(names, ", ")), 24),
			trunc(orDash(strings.Join(ports, " ")), 14), orDash(strings.Join(p.Containers, ", ")))
	}
	title := "  Active projects (/ to search all)"
	if m.filter != "" {
		title = "  Projects matching \"" + m.filter + "\""
	}
	return styleDim.Render(title) + "\n" + m.table(fmt.Sprintf("  %-40s %-24s %-14s %s", "PROJECT", "PROCESSES", "PORTS", "CONTAINERS"), rows)
}

func (m Model) viewFindings() string {
	fs := m.findings()
	rows := make([]string, len(fs))
	for i, f := range fs {
		rows[i] = fmt.Sprintf("  %s %s", severityStyle[f.Severity].Render(fmt.Sprintf("%-7s", strings.ToUpper(string(f.Severity)))), f.Title)
	}
	if len(fs) == 0 {
		return "  No problems found.\n" + styleDim.Render("  Expectations in the config file let Forge check that your services are running.") + "\n"
	}
	return m.table("  SEVERITY TITLE", rows)
}

func (m Model) viewFinding() string {
	fs := m.findings()
	if len(fs) == 0 {
		return ""
	}
	f := fs[min(m.cursor[tabFindings], len(fs)-1)]
	var b strings.Builder
	fmt.Fprintf(&b, "  %s %s\n\n", severityStyle[f.Severity].Render(strings.ToUpper(string(f.Severity))), styleHeader.Render(f.Title))
	fmt.Fprintf(&b, "  id          %s\n  confidence  %s\n  subject     %s\n\n", f.ID, f.Confidence, f.Subject.Label)
	fmt.Fprintf(&b, "  %s\n\n", wrap(f.Explanation, m.width-4, "  "))
	b.WriteString(styleHeader.Render("  Evidence") + "\n")
	for _, e := range f.Evidence {
		fmt.Fprintf(&b, "  %-18s %s %s\n", trunc(e.Label, 18), platform.RedactHome(e.Value), styleDim.Render("("+e.Source+")"))
	}
	fmt.Fprintf(&b, "\n%s\n  %s\n", styleHeader.Render("  Next step"), wrap(f.NextStep, m.width-4, "  "))
	return b.String()
}

// ---- helpers ----

func limitations(runs []domain.CollectorRun) string {
	var out []string
	for _, r := range runs {
		switch r.Status {
		case domain.RunFailed:
			out = append(out, fmt.Sprintf("  %s unavailable: %s", r.Collector, firstLine(r.Error)))
		case domain.RunPartial:
			for _, w := range r.Warnings {
				out = append(out, "  "+r.Collector+": "+w.Message)
			}
		}
	}
	return strings.Join(out, "\n")
}

func countTCP(ls []domain.Listener) int {
	n := 0
	for _, l := range ls {
		if l.Protocol == domain.TCP {
			n++
		}
	}
	return n
}

// bar draws a horizontal gauge of width w.
func bar(v, total float64, w int) string {
	if total <= 0 {
		return strings.Repeat("░", w)
	}
	n := int(v / total * float64(w))
	n = min(max(n, 0), w)
	return strings.Repeat("█", n) + strings.Repeat("░", w-n)
}

func val(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func uval(p *uint64) uint64 {
	if p == nil {
		return 0
	}
	return *p
}

func pct(p *float64) string {
	if p == nil {
		return "?"
	}
	return fmt.Sprintf("%.1f%%", *p)
}

func bytesPtr(p *uint64) string {
	if p == nil {
		return "?"
	}
	return bytes(*p)
}

func bytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func path(p *string) string {
	if p == nil {
		return "?"
	}
	return platform.RedactHome(*p)
}

func deref(p *string) string {
	if p == nil {
		return "?"
	}
	return *p
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

func trunc(s string, n int) string {
	if n <= 1 || lipgloss.Width(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) > n-1 {
		r = r[:n-1]
	}
	return string(r) + "…"
}

func padRight(s string, n int) string {
	if w := lipgloss.Width(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// wrap breaks text into lines of at most width runes, indenting continuations.
func wrap(s string, width int, indent string) string {
	if width < 20 {
		return s
	}
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && len([]rune(line))+1+len([]rune(w)) > width {
			lines = append(lines, line)
			line = w
			continue
		}
		if line == "" {
			line = w
		} else {
			line += " " + w
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"+indent)
}
