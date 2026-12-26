package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/launch"
	"github.com/mranandkumarsharma/forge/internal/live"
)

type fakeActor struct {
	previews []actions.Request
	executed []string
	refuse   error
}

func (a *fakeActor) Preview(_ context.Context, req actions.Request, _ live.Result) (actions.Plan, error) {
	a.previews = append(a.previews, req)
	if a.refuse != nil {
		return actions.Plan{}, a.refuse
	}
	return actions.Plan{ID: "p1", Kind: req.Kind, Title: "Stop node (PID 10)", Steps: []string{"Stop node (PID 10, started …)"}, Warnings: []string{"It is listening on port 3000"}}, nil
}

func (a *fakeActor) Execute(_ context.Context, id string) (actions.Result, error) {
	a.executed = append(a.executed, id)
	return actions.Result{PlanID: id, OK: true, Steps: []actions.StepResult{{Description: "Stop node", OK: true, Detail: "exited"}}}, nil
}

// invalidatingSource records cache invalidations.
type invalidatingSource struct {
	fakeSource
	invalidated int
}

func (s *invalidatingSource) Invalidate() { s.invalidated++ }

// press sends keys and runs any resulting command once, feeding its message
// back, the way Bubble Tea's loop does.
func press(m Model, keys ...tea.Msg) Model {
	for _, k := range keys {
		next, cmd := m.Update(k)
		m = next.(Model)
		if cmd != nil {
			if msg := cmd(); msg != nil {
				next, _ = m.Update(msg)
				m = next.(Model)
			}
		}
	}
	return m
}

func interactive(t *testing.T, a *fakeActor) (Model, *invalidatingSource) {
	t.Helper()
	src := &invalidatingSource{fakeSource: fakeSource{res: sample()}}
	m := New(src, time.Second, "test", Options{Actor: a, Open: func(t launch.Target, dir, _ string) (string, error) { return "TestApp", nil }})
	return send(m, tea.WindowSizeMsg{Width: 120, Height: 40}, resultMsg{res: sample()}), src
}

func TestStopProcessNeedsY(t *testing.T) {
	a := &fakeActor{}
	m, src := interactive(t, a)
	m = press(m, keys("2")...) // processes, sorted by CPU: node first
	m = press(m, keys("x")...)
	if len(a.previews) != 1 || a.previews[0].Kind != actions.ProcessStop || a.previews[0].PID != 10 || a.previews[0].StartTime == 0 {
		t.Fatalf("previews = %+v", a.previews)
	}
	v := m.render()
	mustContain(t, v, "Stop node (PID 10)?", "listening on port 3000", "y confirm")
	if len(a.executed) != 0 {
		t.Fatal("executed before confirmation")
	}
	m = press(m, keys("enter")...) // Enter must not confirm
	if len(a.executed) != 0 || m.modal.kind != modalConfirm {
		t.Fatal("enter confirmed the action")
	}
	m = press(m, keys("y")...)
	if len(a.executed) != 1 {
		t.Fatalf("not executed after y: %v", a.executed)
	}
	mustContain(t, m.render(), "Done", "exited", "activity log")
	if src.invalidated != 1 {
		t.Errorf("cache not invalidated after the change: %d", src.invalidated)
	}
	m = press(m, keys("j")...) // any key closes the result
	if m.modal.kind != modalNone {
		t.Error("result did not close")
	}
}

func TestCancelNeverExecutes(t *testing.T) {
	a := &fakeActor{}
	m, _ := interactive(t, a)
	m = press(m, keys("2 x n")...)
	if len(a.executed) != 0 || m.modal.kind != modalNone {
		t.Fatalf("executed=%v modal=%v", a.executed, m.modal.kind)
	}
}

func TestRefusalIsExplained(t *testing.T) {
	a := &fakeActor{refuse: errors.New("refused: postgres (PID 20) belongs to another user")}
	m, _ := interactive(t, a)
	m = press(m, keys("2 s x")...) // sort by memory: postgres first
	v := m.render()
	mustContain(t, v, "Can't do that", "belongs to another user")
	if strings.Contains(v, "y confirm") {
		t.Error("offered confirmation for a refused action")
	}
}

func TestTabSpecificActions(t *testing.T) {
	a := &fakeActor{}
	m, _ := interactive(t, a)
	press(m, keys("3 x")...) // ports: free the selected port
	press(m, keys("4 R")...) // containers: restart
	press(m, keys("5 x")...) // projects: stop project
	want := []actions.Kind{actions.PortFree, actions.ContainerRestart, actions.ProjectStop}
	if len(a.previews) != len(want) {
		t.Fatalf("previews = %+v", a.previews)
	}
	for i, k := range want {
		if a.previews[i].Kind != k {
			t.Errorf("preview %d = %s, want %s", i, a.previews[i].Kind, k)
		}
	}
	if a.previews[0].Port != 3000 || a.previews[1].ContainerID != "c1" || a.previews[2].Project != "/u/code/web" {
		t.Errorf("targets = %+v", a.previews)
	}
}

func TestOpenProject(t *testing.T) {
	m, _ := interactive(t, &fakeActor{})
	m = press(m, keys("5 e")...)
	mustContain(t, m.render(), "Opened in TestApp")
}

func TestReadOnlyWithoutActor(t *testing.T) {
	m := loaded(t) // no Options: view-only
	m = press(m, keys("2 x")...)
	if m.modal.kind != modalNone {
		t.Fatal("actions available without an actor")
	}
	mustContain(t, m.render(), "read-only")
}

type slowActor struct {
	fakeActor
	ctx chan context.Context
}

func (a *slowActor) Execute(ctx context.Context, id string) (actions.Result, error) {
	a.ctx <- ctx
	<-ctx.Done()
	return actions.Result{PlanID: id, Steps: []actions.StepResult{{Description: "Start api", Detail: "canceled"}}}, nil
}

func TestCtrlCInOverlays(t *testing.T) {
	ctrlC := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	quits := func(m Model) bool {
		_, cmd := m.Update(ctrlC)
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	m, _ := interactive(t, &fakeActor{})
	for _, k := range []modalKind{modalPreparing, modalConfirm, modalChoose, modalDone, modalError} {
		m.modal.kind = k
		if !quits(m) {
			t.Errorf("overlay %d ignores ctrl+c", k)
		}
	}
	m.modal, m.editing = modal{}, true
	if !quits(m) {
		t.Error("ctrl+c while typing a filter is ignored")
	}

	// A running action is stopped first, so that its end is recorded.
	a := &slowActor{ctx: make(chan context.Context, 1)}
	m, _ = interactive(t, &a.fakeActor)
	m.opts.Actor = a
	m = press(m, keys("2 x")...)
	next, cmd := m.Update(keys("y")[0])
	m = next.(Model)
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-a.ctx
	if quits(m) {
		t.Error("quit in the middle of an action")
	}
	select {
	case msg := <-done:
		mustContain(t, send(m, msg).render(), "Finished with problems", "canceled")
	case <-time.After(5 * time.Second):
		t.Fatal("ctrl+c did not stop the action")
	}
}
