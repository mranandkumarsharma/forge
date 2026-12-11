package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/runner"
)

// LogSource finds output of processes Forge started; *runner.Runner
// implements it.
type LogSource interface {
	ForPID(pid int) (runner.Started, bool)
	ForRunnable(id string) (runner.Started, bool)
}

// choice is one line of a pick-one overlay: either an action to preview or
// a log to open.
type choice struct {
	label string
	req   *actions.Request
	log   *logTarget
}

// logTarget is where a log pane reads from: a container or a log file.
type logTarget struct {
	title     string
	container string
	path      string
}

// logPane is the full-screen log view. It reloads on every refresh tick so
// it follows the output.
type logPane struct {
	target  logTarget
	text    string
	err     error
	loaded  bool
	fromEnd int // lines scrolled up from the bottom; 0 follows new output
}

type logsMsg struct {
	target logTarget
	text   string
	err    error
}

const noStartHelp = "No start command found. Forge looks for a dev, start or serve script in package.json, a compose file, and Procfile entries."

const noLogsHelp = "No logs for this. Forge has output only for commands it started (S on the Projects tab) and for containers; macOS does not let it read other processes' output."

// startKey handles S on the Projects tab: preview the project's only start
// command, or let the user pick one.
func (m Model) startKey(root string) (Model, tea.Cmd) {
	if m.opts.Runnables == nil {
		return m, nil
	}
	rns := m.opts.Runnables(root)
	switch len(rns) {
	case 0:
		m.modal = modal{kind: modalError, text: noStartHelp}
		return m, nil
	case 1:
		return m.preview(startRequest(root, rns[0]))
	}
	cs := make([]choice, len(rns))
	for i, rn := range rns {
		req := startRequest(root, rn)
		cs[i] = choice{label: fmt.Sprintf("%-10s %s  (%s)", rn.Name, rn.Display, rn.Source), req: &req}
	}
	m.modal = modal{kind: modalChoose, text: "Start " + filepath.Base(root) + " with", choices: cs}
	return m, nil
}

func startRequest(root string, rn discover.Runnable) actions.Request {
	return actions.Request{Kind: actions.ProjectStart, Project: root, Runnable: rn.ID}
}

// projectLogs lists the logs available for a project: commands Forge
// started from it and its containers.
func (m Model) projectLogs(root string, containers []string) []choice {
	var cs []choice
	if m.opts.Logs != nil && m.opts.Runnables != nil {
		for _, rn := range m.opts.Runnables(root) {
			if st, ok := m.opts.Logs.ForRunnable(rn.ID); ok {
				label := fmt.Sprintf("%-10s %s  (started %s)", rn.Name, rn.Display, st.StartedAt.Format("Jan 2 15:04"))
				cs = append(cs, choice{label: label, log: &logTarget{title: filepath.Base(root) + ": " + rn.Display, path: st.Log}})
			}
		}
	}
	if m.opts.ContainerLogs != nil {
		for _, c := range m.containers() {
			for _, name := range containers {
				if c.Name == name {
					cs = append(cs, choice{label: fmt.Sprintf("%-10s %s (%s)", "container", c.Name, c.State), log: &logTarget{title: "container " + c.Name, container: c.ID}})
				}
			}
		}
	}
	return cs
}

// logsKey handles L: open the log of the selected row, or choose one when a
// project has several.
func (m Model) logsKey() (Model, tea.Cmd, bool) {
	switch m.tab {
	case tabProcesses:
		rows := m.processes()
		if len(rows) == 0 || m.opts.Logs == nil {
			return m, nil, false
		}
		p := rows[min(m.cursor[m.tab], len(rows)-1)]
		st, ok := m.opts.Logs.ForPID(p.PID)
		if !ok {
			m.modal = modal{kind: modalError, text: noLogsHelp}
			return m, nil, true
		}
		mm, cmd := m.openLogs(logTarget{title: fmt.Sprintf("%s (PID %d)", p.Name, p.PID), path: st.Log})
		return mm, cmd, true
	case tabContainers:
		rows := m.containers()
		if len(rows) == 0 || m.opts.ContainerLogs == nil {
			return m, nil, false
		}
		c := rows[min(m.cursor[m.tab], len(rows)-1)]
		mm, cmd := m.openLogs(logTarget{title: "container " + c.Name, container: c.ID})
		return mm, cmd, true
	case tabProjects:
		rows := m.projects()
		if len(rows) == 0 {
			return m, nil, false
		}
		p := rows[min(m.cursor[m.tab], len(rows)-1)]
		cs := m.projectLogs(p.Root, p.Containers)
		switch len(cs) {
		case 0:
			m.modal = modal{kind: modalError, text: noLogsHelp}
			return m, nil, true
		case 1:
			mm, cmd := m.openLogs(*cs[0].log)
			return mm, cmd, true
		}
		m.modal = modal{kind: modalChoose, text: "Logs for " + platform.RedactHome(p.Root), choices: cs}
		return m, nil, true
	}
	return m, nil, false
}

// pick acts on the chosen line of a pick-one overlay.
func (m Model) pick(i int) (tea.Model, tea.Cmd) {
	if i < 0 || i >= len(m.modal.choices) {
		return m, nil
	}
	c := m.modal.choices[i]
	m.modal = modal{}
	switch {
	case c.req != nil:
		return m.preview(*c.req)
	case c.log != nil:
		return m.openLogs(*c.log)
	}
	return m, nil
}

func (m Model) chooseKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "q", "n":
		m.modal = modal{}
	case "down", "j":
		m.modal.sel = min(m.modal.sel+1, len(m.modal.choices)-1)
	case "up", "k":
		m.modal.sel = max(m.modal.sel-1, 0)
	case "enter":
		return m.pick(m.modal.sel)
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			return m.pick(int(key[0] - '1'))
		}
	}
	return m, nil
}

func (m Model) openLogs(t logTarget) (Model, tea.Cmd) {
	m.logs = &logPane{target: t}
	return m, m.loadLogs()
}

func (m Model) loadLogs() tea.Cmd {
	if m.logs == nil {
		return nil
	}
	t, read := m.logs.target, m.opts.ContainerLogs
	return func() tea.Msg {
		if t.container == "" {
			return logsMsg{target: t, text: runner.Tail(t.path, 64<<10)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		text, err := read(ctx, t.container, 300)
		return logsMsg{target: t, text: text, err: err}
	}
}

func (m Model) logPaneKey(key string) (tea.Model, tea.Cmd) {
	lines := len(m.logLines())
	page := max(m.logHeight()-1, 1)
	switch key {
	case "esc", "q", "L":
		m.logs = nil
	case "ctrl+c":
		return m, tea.Quit
	case "up", "k":
		m.logs.fromEnd = min(m.logs.fromEnd+1, max(lines-m.logHeight(), 0))
	case "down", "j":
		m.logs.fromEnd = max(m.logs.fromEnd-1, 0)
	case "pgup", "b":
		m.logs.fromEnd = min(m.logs.fromEnd+page, max(lines-m.logHeight(), 0))
	case "pgdown", "space", " ":
		m.logs.fromEnd = max(m.logs.fromEnd-page, 0)
	case "g", "home":
		m.logs.fromEnd = max(lines-m.logHeight(), 0)
	case "G", "end":
		m.logs.fromEnd = 0
	case "r":
		return m, m.loadLogs()
	}
	return m, nil
}

// logHeight is the number of log lines that fit under the pane's header.
func (m Model) logHeight() int { return max(m.height-7, 1) }

func (m Model) logLines() []string {
	if m.logs == nil || m.logs.text == "" {
		return nil
	}
	text := strings.ReplaceAll(strings.TrimRight(m.logs.text, "\n"), "\t", "    ")
	return strings.Split(text, "\n")
}

func (m Model) viewLogs() string {
	var b strings.Builder
	src := platform.RedactHome(m.logs.target.path)
	if m.logs.target.container != "" {
		src = "docker logs (last 300 lines)"
	}
	fmt.Fprintf(&b, "  %s  %s\n\n", styleHeader.Render("Logs: "+m.logs.target.title), styleDim.Render(src))
	switch {
	case m.logs.err != nil:
		b.WriteString("  Could not read logs: " + m.logs.err.Error() + "\n")
		return b.String()
	case !m.logs.loaded:
		b.WriteString("  Reading…\n")
		return b.String()
	}
	lines := m.logLines()
	if len(lines) == 0 {
		b.WriteString(styleDim.Render("  (no output yet)") + "\n")
		return b.String()
	}
	h := m.logHeight()
	end := max(len(lines)-m.logs.fromEnd, 0)
	start := max(end-h, 0)
	for _, l := range lines[start:end] {
		b.WriteString("  " + trunc(l, m.width-3) + "\n")
	}
	return b.String()
}

func (m Model) viewChoose() string {
	var b strings.Builder
	fmt.Fprintf(&b, "  %s\n\n", styleHeader.Render(m.modal.text))
	for i, c := range m.modal.choices {
		line := fmt.Sprintf("%d  %s", i+1, trunc(c.label, m.width-8))
		if i == m.modal.sel {
			line = styleSelected.Render(line)
		}
		b.WriteString("  " + line + "\n")
	}
	b.WriteString("\n" + styleDim.Render("  Enter or a number picks · esc cancels") + "\n")
	return b.String()
}
