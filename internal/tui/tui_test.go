package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/store"
)

type fakeSource struct {
	res live.Result
	err error
}

func (f fakeSource) Current(context.Context) (live.Result, error) { return f.res, f.err }

func fp(v float64) *float64 { return &v }
func up(v uint64) *uint64   { return &v }
func ip(v int) *int         { return &v }
func sp(v string) *string   { return &v }

func sample() live.Result {
	t0 := time.Now()
	snap := store.Snapshot{TakenAt: t0,
		Host: &domain.Host{OSVersion: "27.2", Arch: "arm64", CPUCount: 8, CPUPercent: fp(25), MemTotal: 16 << 30, MemAvailable: up(8 << 30)},
		Processes: []domain.Process{
			{ProcessKey: domain.ProcessKey{PID: 10, StartTime: t0}, Name: "node", Own: true, CPUPercent: fp(50), RSSBytes: up(300 << 20), Cwd: sp("/u/code/web")},
			{ProcessKey: domain.ProcessKey{PID: 20, StartTime: t0}, Name: "postgres", CPUPercent: fp(5), RSSBytes: up(900 << 20)},
			{ProcessKey: domain.ProcessKey{PID: 30, StartTime: t0}, Name: "ssh", Own: true, CPUPercent: fp(0), RSSBytes: up(5 << 20)},
		},
		Listeners: []domain.Listener{
			{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: ip(10), Source: "kernel"},
			{Protocol: domain.TCP, Address: "*", Port: 8080, PID: ip(30), Source: "kernel"},
			{Protocol: domain.TCP, Address: "*", Port: 9999, Source: "kernel"},
		},
		Docker: &domain.Docker{Engine: domain.DockerEngine{Kind: "colima"}, Containers: []domain.Container{
			{ID: "c1", Name: "api", Image: "api:dev", State: "running", Health: sp("unhealthy"), Ports: []domain.PortBinding{{HostPort: 8080, ContainerPort: 80, Protocol: domain.TCP}}},
		}},
		Projects: []domain.Project{{Root: "/u/code/web", Markers: []string{"package.json"}}, {Root: "/u/code/idle", Markers: []string{"go.mod"}}},
		Findings: []domain.Finding{{ID: "container.unhealthy:abcdef", RuleID: "container.unhealthy", Severity: domain.SeverityError,
			Title: "Container api is unhealthy", Explanation: "Health check failing.", Confidence: "high", NextStep: "docker inspect api",
			Subject: domain.EntityRef{Label: "container api"}, Evidence: []domain.Evidence{{Label: "health", Value: "unhealthy", Source: "docker"}}}},
	}
	return live.Result{Analysis: engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}}
}

func loaded(t *testing.T) Model {
	t.Helper()
	m := New(fakeSource{res: sample()}, time.Second, "test")
	return send(m, tea.WindowSizeMsg{Width: 120, Height: 40}, resultMsg{res: sample()})
}

func send(m Model, msgs ...tea.Msg) Model {
	for _, msg := range msgs {
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func keys(s string) []tea.Msg {
	special := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "down": tea.KeyDown}
	var out []tea.Msg
	for _, k := range strings.Split(s, " ") {
		if code, ok := special[k]; ok {
			out = append(out, tea.KeyPressMsg{Code: code})
		} else {
			out = append(out, tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
		}
	}
	return out
}

func mustContain(t *testing.T, view string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(view, w) {
			t.Errorf("view missing %q:\n%s", w, view)
		}
	}
}

func TestLoadingAndError(t *testing.T) {
	m := send(New(fakeSource{}, time.Second, "test"), tea.WindowSizeMsg{Width: 100, Height: 20})
	mustContain(t, m.render(), "Collecting")
	m = send(m, resultMsg{err: errors.New("engine down")})
	mustContain(t, m.render(), "Collection failed: engine down", "error: engine down")
}

func TestOverview(t *testing.T) {
	mustContain(t, loaded(t).render(), "forge top test", "read-only", "macOS 27.2", "25.0%",
		"3 processes · 3 listening ports · 1 running containers · 1 active projects",
		"Container api is unhealthy", "Findings (1)")
}

func TestProcessesSortAndFilter(t *testing.T) {
	m := send(loaded(t), keys("2")...)
	v := m.render()
	if strings.Index(v, "node") > strings.Index(v, "postgres") {
		t.Error("default sort is not by CPU")
	}
	m = send(m, keys("s")...) // memory
	v = m.render()
	if strings.Index(v, "postgres") > strings.Index(v, "node") {
		t.Error("memory sort wrong")
	}
	mustContain(t, v, "s sort (memory)")
	m = send(m, keys("/ p o s enter")...)
	v = m.render()
	if strings.Contains(v, " node ") || !strings.Contains(v, "postgres") {
		t.Errorf("filter not applied:\n%s", v)
	}
	m = send(m, keys("esc")...)
	mustContain(t, m.render(), "node")
}

func TestPortsShowForwardedContainer(t *testing.T) {
	m := send(loaded(t), keys("3")...)
	mustContain(t, m.render(), "ssh → container api", "unknown (permission)", "3000")
}

func TestProjectsActiveOnly(t *testing.T) {
	m := send(loaded(t), keys("5")...)
	v := m.render()
	mustContain(t, v, "/u/code/web", "node", "3000")
	if strings.Contains(v, "/u/code/idle") {
		t.Error("idle project shown without a filter")
	}
	m = send(m, keys("/ i d l e enter")...)
	mustContain(t, m.render(), "/u/code/idle")
}

func TestFindingDetail(t *testing.T) {
	m := send(loaded(t), keys("6 enter")...)
	mustContain(t, m.render(), "Evidence", "unhealthy", "(docker)", "Next step", "docker inspect api", "container.unhealthy:abcdef")
	m = send(m, keys("esc")...)
	if strings.Contains(m.render(), "Next step") {
		t.Error("esc did not leave detail view")
	}
}

func TestCursorBounds(t *testing.T) {
	m := send(loaded(t), keys("2 down down down down down")...)
	if m.cursor[tabProcesses] != 2 {
		t.Errorf("cursor = %d, want clamped at 2", m.cursor[tabProcesses])
	}
	m = send(m, keys("g")...)
	if m.cursor[tabProcesses] != 0 {
		t.Error("g did not go to top")
	}
}

func TestQuit(t *testing.T) {
	_, cmd := loaded(t).Update(keys("q")[0])
	if cmd == nil {
		t.Fatal("q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q did not quit")
	}
}

func TestTinyTerminalDoesNotPanic(t *testing.T) {
	m := send(loaded(t), tea.WindowSizeMsg{Width: 10, Height: 3})
	for _, k := range []string{"1", "2", "3", "4", "5", "6"} {
		m = send(m, keys(k)...)
		_ = m.render()
	}
}

// Every refresh must lead to one next refresh. Pressing r used to add
// another timer that never ended.
func TestRefreshKeepsOneTimer(t *testing.T) {
	m := loaded(t) // the timer after the first result is running
	first := m.ticks
	next, cmd := m.Update(keys("r")[0])
	m = next.(Model)
	if cmd == nil {
		t.Fatal("r did not refresh")
	}
	m = send(m, resultMsg{res: sample()}) // starts a new timer
	if _, cmd := m.Update(tickMsg{first}); cmd != nil {
		t.Error("the old timer still refreshes")
	}
	if _, cmd := m.Update(tickMsg{m.ticks}); cmd == nil {
		t.Error("the new timer does not refresh")
	}
}
