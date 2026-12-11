// Package actions is the only place Forge changes the machine.
//
// Every action is two steps. Preview builds a plan from current
// observations, describing exactly what will happen and to which identity
// (process PID + start time, container ID, file path), and stores it with a
// random ID that expires. Execute takes that ID once, re-checks every
// target's identity immediately before acting, performs the steps, and
// writes an audit record. Nothing in this package runs without an explicit
// execute call, which the UIs issue only after the user confirms.
package actions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/store"
)

// Kind names an action.
type Kind string

const (
	ProcessStop      Kind = "process.stop" // SIGTERM
	ProcessKill      Kind = "process.kill" // SIGKILL
	ContainerStop    Kind = "container.stop"
	ContainerStart   Kind = "container.start"
	ContainerRestart Kind = "container.restart"
	PortFree         Kind = "port.free"      // stop whatever owns the port
	ProjectStop      Kind = "project.stop"   // stop a project's processes and containers
	Cleanup          Kind = "cleanup"        // remove selected cleanup candidates
	ProjectStart     Kind = "project.start"  // run a start command found in the project
	EnvUp            Kind = "env.up"         // start a project's forge.yaml services
	EnvDown          Kind = "env.down"       // stop them
	ProjectRepair    Kind = "project.repair" // fixes offered by forge check
)

// Request asks for a preview. Only the fields relevant to Kind are used.
type Request struct {
	Kind        Kind     `json:"kind"`
	PID         int      `json:"pid,omitempty"`
	StartTime   int64    `json:"start_time_ms,omitempty"` // required for process actions
	ContainerID string   `json:"container_id,omitempty"`
	Port        int      `json:"port,omitempty"`
	Project     string   `json:"project,omitempty"`
	Candidates  []string `json:"candidates,omitempty"` // cleanup candidate IDs
	Runnable    string   `json:"runnable,omitempty"`   // start command ID (from discover.Runnables)
	Services    []string `json:"services,omitempty"`   // env.up, env.down: limit to these
	FreePorts   bool     `json:"free_ports,omitempty"` // env.up: stop whatever holds a needed port
}

// Plan is a previewed action awaiting confirmation.
type Plan struct {
	ID        string    `json:"id"`
	Kind      Kind      `json:"kind"`
	Title     string    `json:"title"`
	Steps     []string  `json:"steps"`    // what will happen, one line per step
	Warnings  []string  `json:"warnings"` // things the user should know first
	ExpiresAt time.Time `json:"expires_at"`

	steps []step
}

// step is one change with its identity check.
type step struct {
	describe string
	// verify confirms the target is still the one previewed.
	verify func(ctx context.Context) error
	// run performs the change and returns a short outcome.
	run func(ctx context.Context) (string, error)
}

// StepResult is the outcome of one step.
type StepResult struct {
	Description string `json:"description"`
	OK          bool   `json:"ok"`
	Detail      string `json:"detail,omitempty"`
}

// Result is the outcome of an executed plan.
type Result struct {
	PlanID string       `json:"plan_id"`
	Title  string       `json:"title"`
	OK     bool         `json:"ok"`
	Steps  []StepResult `json:"steps"`
}

// Errors returned by Execute.
var (
	ErrUnknownPlan = errors.New("unknown, already used, or expired plan: preview the action again")
	ErrRefused     = errors.New("refused")
)

// PlanTTL is how long a preview stays valid.
const PlanTTL = 2 * time.Minute

// Engine holds pending plans and records executed ones.
type Engine struct {
	Store *store.Store // audit log; nil disables recording (tests)
	// Progress, if set, is called before each step runs (done is nil) and
	// again with its result.
	Progress func(describe string, done *StepResult)
	now      func() time.Time

	mu    sync.Mutex
	plans map[string]*Plan
}

// NewEngine returns an engine recording to st.
func NewEngine(st *store.Store) *Engine {
	return &Engine{Store: st, now: time.Now, plans: map[string]*Plan{}}
}

// register stores a plan built by a planner and returns its public view.
func (e *Engine) register(kind Kind, title string, steps []step, warnings []string) (Plan, error) {
	if len(steps) == 0 {
		return Plan{}, fmt.Errorf("%w: nothing to do", ErrRefused)
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return Plan{}, err
	}
	p := &Plan{ID: hex.EncodeToString(b), Kind: kind, Title: title, Warnings: warnings,
		ExpiresAt: e.now().Add(PlanTTL), steps: steps}
	if p.Warnings == nil {
		p.Warnings = []string{}
	}
	for _, s := range steps {
		p.Steps = append(p.Steps, s.describe)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, old := range e.plans { // drop expired plans
		if e.now().After(old.ExpiresAt) {
			delete(e.plans, id)
		}
	}
	e.plans[p.ID] = p
	return *p, nil
}

// Execute runs a previewed plan once. Each step re-verifies its target
// first; a step whose target changed is skipped, not forced.
func (e *Engine) Execute(ctx context.Context, planID string) (Result, error) {
	e.mu.Lock()
	p, ok := e.plans[planID]
	if ok {
		delete(e.plans, planID) // single use, even if it fails
	}
	e.mu.Unlock()
	if !ok || e.now().After(p.ExpiresAt) {
		return Result{}, ErrUnknownPlan
	}

	res := Result{PlanID: p.ID, Title: p.Title, OK: true}
	for _, s := range p.steps {
		sr := StepResult{Description: s.describe}
		if e.Progress != nil {
			e.Progress(s.describe, nil)
		}
		if err := s.verify(ctx); err != nil {
			sr.Detail = "skipped: " + err.Error()
		} else if detail, err := s.run(ctx); err != nil {
			sr.Detail = err.Error()
		} else {
			sr.OK, sr.Detail = true, detail
		}
		res.OK = res.OK && sr.OK
		res.Steps = append(res.Steps, sr)
		if e.Progress != nil {
			e.Progress(s.describe, &sr)
		}
	}

	if e.Store != nil {
		rec := store.ActionRecord{PlanID: p.ID, Kind: string(p.Kind), Title: p.Title, ExecutedAt: e.now(), OK: res.OK}
		for _, sr := range res.Steps {
			// First line only: the rest can be program output, which may hold
			// secrets and is never stored.
			detail, _, _ := strings.Cut(sr.Detail, "\n")
			rec.Steps = append(rec.Steps, store.ActionStepLine{Description: sr.Description, OK: sr.OK, Detail: detail})
		}
		// The change already happened; an audit failure is reported, not hidden.
		if _, err := e.Store.RecordAction(context.WithoutCancel(ctx), rec); err != nil {
			res.Steps = append(res.Steps, StepResult{Description: "record in audit log", Detail: err.Error()})
		}
	}
	return res, nil
}
