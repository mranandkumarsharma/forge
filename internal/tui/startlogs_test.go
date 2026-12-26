package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/runner"
)

// fakeLogs knows start records by runnable ID and PID.
type fakeLogs map[string]runner.Started

func (f fakeLogs) ForRunnable(id string) (runner.Started, bool) { s, ok := f[id]; return s, ok }
func (f fakeLogs) ForPID(pid int) (runner.Started, bool) {
	for _, s := range f {
		if s.PID == pid {
			return s, true
		}
	}
	return runner.Started{}, false
}

func runnables(names ...string) func(string) []discover.Runnable {
	return func(root string) []discover.Runnable {
		var out []discover.Runnable
		for _, n := range names {
			out = append(out, discover.Runnable{ID: "id-" + n, Project: root, Name: n, Kind: "process", Display: "npm run " + n, Source: "package.json"})
		}
		return out
	}
}

func withOpts(t *testing.T, o Options) Model {
	t.Helper()
	m := New(fakeSource{res: sample()}, time.Second, "test", o)
	return send(m, tea.WindowSizeMsg{Width: 120, Height: 40}, resultMsg{res: sample()})
}

func TestStartSingleCommandPreviews(t *testing.T) {
	a := &fakeActor{}
	m := withOpts(t, Options{Actor: a, Runnables: runnables("dev")})
	mustContain(t, press(m, keys("5")...).render(), "S start")
	m = press(m, keys("5 S")...)
	if len(a.previews) != 1 || a.previews[0].Kind != actions.ProjectStart || a.previews[0].Project != "/u/code/web" || a.previews[0].Runnable != "id-dev" {
		t.Fatalf("previews = %+v", a.previews)
	}
	if m.modal.kind != modalConfirm || len(a.executed) != 0 {
		t.Fatal("start must wait for confirmation")
	}
}

func TestStartChoosesAmongCommands(t *testing.T) {
	a := &fakeActor{}
	m := withOpts(t, Options{Actor: a, Runnables: runnables("web", "worker")})
	m = press(m, keys("5 S")...)
	mustContain(t, m.render(), "Start web with", "1  web", "2  worker")
	if len(a.previews) != 0 {
		t.Fatal("previewed before a choice")
	}
	m = press(m, keys("2")...)
	if len(a.previews) != 1 || a.previews[0].Runnable != "id-worker" {
		t.Fatalf("previews = %+v", a.previews)
	}
	// esc cancels the list without doing anything
	m = press(withOpts(t, Options{Actor: a, Runnables: runnables("web", "worker")}), keys("5 S esc")...)
	if m.modal.kind != modalNone || len(a.previews) != 1 {
		t.Fatalf("modal=%v previews=%d", m.modal.kind, len(a.previews))
	}
}

func TestStartWithoutCommandsExplains(t *testing.T) {
	m := withOpts(t, Options{Actor: &fakeActor{}, Runnables: runnables()})
	mustContain(t, press(m, keys("5 S")...).render(), "Can't do that", "No start command found")
}

func TestProjectLogsReadOnly(t *testing.T) {
	log := filepath.Join(t.TempDir(), "web-dev.log")
	if err := os.WriteFile(log, []byte("\x1b[32mready\x1b[0m on http://localhost:3000\nGET / 200\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := fakeLogs{"id-dev": {PID: 10, RunnableID: "id-dev", Log: log, StartedAt: time.Now()}}
	// No Actor: forge top --read-only still shows logs.
	m := withOpts(t, Options{Logs: logs, Runnables: runnables("dev")})
	mustContain(t, press(m, keys("5")...).render(), "L logs")
	m = press(m, keys("5 L")...)
	v := m.render()
	mustContain(t, v, "Logs: web: npm run dev", "ready on http://localhost:3000", "GET / 200", "esc close")
	if strings.Contains(v, "\x1b[32m") {
		t.Error("color codes not stripped")
	}
	m = press(m, keys("esc")...)
	if m.logs != nil {
		t.Fatal("esc did not close the log pane")
	}
	// The same log by PID from the Processes tab.
	mustContain(t, press(m, keys("2 L")...).render(), "Logs: node (PID 10)", "GET / 200")
}

func TestLogsFollowOnRefresh(t *testing.T) {
	log := filepath.Join(t.TempDir(), "x.log")
	os.WriteFile(log, []byte("one\n"), 0o600)
	m := withOpts(t, Options{Logs: fakeLogs{"id-dev": {PID: 10, RunnableID: "id-dev", Log: log}}, Runnables: runnables("dev")})
	m = press(m, keys("5 L")...)
	os.WriteFile(log, []byte("one\ntwo\n"), 0o600)
	next, cmd := m.Update(tickMsg{m.ticks})
	m = next.(Model)
	for _, msg := range cmd().(tea.BatchMsg) {
		if msg != nil {
			next, _ = m.Update(msg())
			m = next.(Model)
		}
	}
	mustContain(t, m.render(), "two")
}

func TestNoLogsExplains(t *testing.T) {
	m := withOpts(t, Options{Logs: fakeLogs{}, Runnables: runnables("dev")})
	mustContain(t, press(m, keys("2 L")...).render(), "only for commands it started")
	mustContain(t, press(m, keys("5 L")...).render(), "only for commands it started")
}

func TestContainerLogs(t *testing.T) {
	var asked string
	m := withOpts(t, Options{ContainerLogs: func(_ context.Context, id string, tail int) (string, error) {
		asked = id
		return "listening on :80\n", nil
	}})
	m = press(m, keys("4 L")...)
	if asked != "c1" {
		t.Fatalf("asked for %q", asked)
	}
	mustContain(t, m.render(), "Logs: container api", "docker logs", "listening on :80")
}

func TestEnvironmentKeys(t *testing.T) {
	a := &fakeActor{}
	m := withOpts(t, Options{Actor: a})
	press(m, keys("5 u")...)
	press(m, keys("5 d")...)
	if len(a.previews) != 2 || a.previews[0].Kind != actions.EnvUp || a.previews[1].Kind != actions.EnvDown || a.previews[0].Project != "/u/code/web" {
		t.Fatalf("previews = %+v", a.previews)
	}
	if len(a.executed) != 0 {
		t.Fatal("executed before confirmation")
	}
}
