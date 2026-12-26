package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/launch"
	"github.com/mranandkumarsharma/forge/internal/live"
)

// Actor previews and executes actions; *actions.Planner implements it.
type Actor interface {
	Preview(ctx context.Context, req actions.Request, res live.Result) (actions.Plan, error)
	Execute(ctx context.Context, planID string) (actions.Result, error)
}

// Opener opens a project in an app; launch.Open matches it.
type Opener func(t launch.Target, dir, preferred string) (string, error)

// Options enables interactive features. A zero Options keeps forge top
// view-only.
type Options struct {
	Actor  Actor
	Open   Opener
	Editor string // preferred apps from the config file
	Term   string

	// Runnables lists a project's start commands (discover.Runnables);
	// nil hides Start.
	Runnables func(root string) []discover.Runnable
	// Logs finds output of processes Forge started; nil hides their logs.
	Logs LogSource
	// ContainerLogs reads container output; nil hides container logs.
	ContainerLogs func(ctx context.Context, id string, tail int) (string, error)
}

// invalidator is implemented by *live.Service: drop the cache after a change.
type invalidator interface{ Invalidate() }

type modalKind int

const (
	modalNone modalKind = iota
	modalPreparing
	modalConfirm
	modalRunning
	modalDone
	modalError
	modalChoose // pick one of several start commands or logs
)

// modal is the confirmation overlay. Every change goes through it.
type modal struct {
	kind   modalKind
	plan   actions.Plan
	result actions.Result
	text   string // error or note; title of a pick-one list

	choices []choice
	sel     int

	stop context.CancelFunc // ends a running action
}

type previewMsg struct {
	plan actions.Plan
	err  error
}

type executedMsg struct {
	res actions.Result
	err error
}

type openedMsg struct {
	note string
}

func (m Model) preview(req actions.Request) (Model, tea.Cmd) {
	if m.opts.Actor == nil || m.res == nil {
		return m, nil
	}
	m.modal = modal{kind: modalPreparing}
	actor, res := m.opts.Actor, *m.res
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p, err := actor.Preview(ctx, req, res)
		return previewMsg{p, err}
	}
}

func (m Model) execute() (Model, tea.Cmd) {
	actor, id := m.opts.Actor, m.modal.plan.ID
	limit := time.Minute
	if m.modal.plan.Kind == actions.EnvUp {
		limit = 30 * time.Minute // each service has its own, shorter limit
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	m.modal.kind, m.modal.stop = modalRunning, cancel
	return m, func() tea.Msg {
		defer cancel()
		r, err := actor.Execute(ctx, id)
		return executedMsg{r, err}
	}
}

// actionKey maps a key on the current tab to an action request or an open.
func (m Model) actionKey(key string) (Model, tea.Cmd, bool) {
	if key == "L" && m.res != nil {
		return m.logsKey() // reading logs changes nothing: allowed read-only
	}
	if m.opts.Actor == nil || m.res == nil {
		return m, nil, false
	}
	switch m.tab {
	case tabProcesses:
		rows := m.processes()
		if len(rows) == 0 || (key != "x" && key != "X") {
			return m, nil, false
		}
		p := rows[min(m.cursor[m.tab], len(rows)-1)]
		kind := actions.ProcessStop
		if key == "X" {
			kind = actions.ProcessKill
		}
		mm, cmd := m.preview(actions.Request{Kind: kind, PID: p.PID, StartTime: p.StartMS})
		return mm, cmd, true
	case tabPorts:
		rows := m.ports()
		if len(rows) == 0 || key != "x" {
			return m, nil, false
		}
		l := rows[min(m.cursor[m.tab], len(rows)-1)]
		mm, cmd := m.preview(actions.Request{Kind: actions.PortFree, Port: l.Port})
		return mm, cmd, true
	case tabContainers:
		rows := m.containers()
		kind, ok := map[string]actions.Kind{"x": actions.ContainerStop, "R": actions.ContainerRestart, "S": actions.ContainerStart}[key]
		if len(rows) == 0 || !ok {
			return m, nil, false
		}
		c := rows[min(m.cursor[m.tab], len(rows)-1)]
		mm, cmd := m.preview(actions.Request{Kind: kind, ContainerID: c.ID})
		return mm, cmd, true
	case tabProjects:
		rows := m.projects()
		if len(rows) == 0 {
			return m, nil, false
		}
		root := rows[min(m.cursor[m.tab], len(rows)-1)].Root
		if key == "x" {
			mm, cmd := m.preview(actions.Request{Kind: actions.ProjectStop, Project: root})
			return mm, cmd, true
		}
		if kind, ok := map[string]actions.Kind{"u": actions.EnvUp, "d": actions.EnvDown}[key]; ok {
			mm, cmd := m.preview(actions.Request{Kind: kind, Project: root})
			return mm, cmd, true
		}
		if key == "S" && m.opts.Runnables != nil {
			mm, cmd := m.startKey(root)
			return mm, cmd, true
		}
		target, ok := map[string]launch.Target{"e": launch.Editor, "f": launch.Finder, "t": launch.Terminal}[key]
		if !ok || m.opts.Open == nil {
			return m, nil, false
		}
		open, pref := m.opts.Open, map[launch.Target]string{launch.Editor: m.opts.Editor, launch.Terminal: m.opts.Term}[target]
		return m, func() tea.Msg {
			app, err := open(target, root, pref)
			if err != nil {
				return openedMsg{"Could not open: " + err.Error()}
			}
			return openedMsg{"Opened in " + app}
		}, true
	}
	return m, nil, false
}

// modalKey handles keys while the overlay is shown. Only "y" confirms.
func (m Model) modalKey(key string) (tea.Model, tea.Cmd) {
	switch m.modal.kind {
	case modalChoose:
		return m.chooseKey(key)
	case modalConfirm:
		switch key {
		case "y", "Y":
			return m.execute()
		case "n", "N", "esc", "q":
			m.modal = modal{}
		}
	case modalDone, modalError:
		m.modal = modal{}
	}
	return m, nil // ignore keys while preparing or running
}

// afterChange drops cached data and refreshes so the screen shows the result.
func (m Model) afterChange() tea.Cmd {
	if inv, ok := m.src.(invalidator); ok {
		inv.Invalidate()
	}
	m.loading = true
	return m.fetch()
}

func (m Model) viewModal() string {
	var b strings.Builder
	switch m.modal.kind {
	case modalChoose:
		return m.viewChoose()
	case modalPreparing:
		b.WriteString("  Preparing a preview…\n")
	case modalError:
		fmt.Fprintf(&b, "  %s\n\n  %s\n\n  %s\n", styleHeader.Render("Can't do that"), wrap(m.modal.text, m.width-4, "  "), styleDim.Render("Press any key."))
	case modalConfirm, modalRunning:
		fmt.Fprintf(&b, "  %s\n\n", styleHeader.Render(m.modal.plan.Title+"?"))
		b.WriteString(styleDim.Render("  Forge will do exactly this, after checking each target is still the same:") + "\n")
		for i, s := range m.modal.plan.Steps {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, wrap(s, m.width-8, "     "))
		}
		for _, w := range m.modal.plan.Warnings {
			fmt.Fprintf(&b, "\n  %s %s\n", severityStyle["warning"].Render("!"), wrap(w, m.width-6, "    "))
		}
		if m.modal.kind == modalRunning {
			b.WriteString("\n  Working…    ctrl+c stop\n")
		} else {
			fmt.Fprintf(&b, "\n  %s confirm    %s cancel\n", styleHeader.Render("y"), styleHeader.Render("n"))
		}
	case modalDone:
		title := "Done"
		if !m.modal.result.OK {
			title = "Finished with problems"
		}
		fmt.Fprintf(&b, "  %s\n\n", styleHeader.Render(title))
		for _, s := range m.modal.result.Steps {
			mark := severityStyle["info"].Render("✓")
			if !s.OK {
				mark = severityStyle["error"].Render("✕")
			}
			fmt.Fprintf(&b, "  %s %s\n", mark, wrap(s.Description, m.width-6, "    "))
			if s.Detail != "" {
				fmt.Fprintf(&b, "    %s\n", styleDim.Render(s.Detail))
			}
		}
		b.WriteString("\n" + styleDim.Render("  Recorded in the activity log. Press any key.") + "\n")
	}
	return b.String()
}

// actionHelp lists the action keys for the current tab.
func (m Model) actionHelp() string {
	if m.opts.Actor == nil {
		return ""
	}
	switch m.tab {
	case tabProcesses:
		return " · x stop · X force stop"
	case tabPorts:
		return " · x free port"
	case tabContainers:
		return " · x stop · R restart · S start"
	case tabProjects:
		h := " · u up · d down · x stop"
		if m.opts.Runnables != nil {
			h += " · S start"
		}
		return h + " · e editor · f Finder · t Terminal"
	}
	return ""
}

// logHelp offers L where the current tab has logs to show.
func (m Model) logHelp() string {
	on := map[tab]bool{
		tabProcesses:  m.opts.Logs != nil,
		tabContainers: m.opts.ContainerLogs != nil,
		tabProjects:   m.opts.Logs != nil || m.opts.ContainerLogs != nil,
	}[m.tab]
	if on {
		return " · L logs"
	}
	return ""
}
