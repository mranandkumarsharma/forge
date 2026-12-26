// Package live provides cached, rate-limited collection for long-running
// views (forge top, the web dashboard). Many open views never multiply
// collection cost: requests within MinInterval reuse the last result, and
// concurrent requests share one in-flight collection.
package live

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// Result is one live collection.
type Result struct {
	engine.Analysis
	// SnapshotID is the saved snapshot, or 0 if this result was not saved.
	SnapshotID int64
	// SavedID is the most recently saved snapshot (possibly older).
	SavedID int64
}

// AnalyzeFunc matches engine.Analyze.
type AnalyzeFunc func(ctx context.Context, cfg config.Config, st *store.Store, command string, o engine.Options) (engine.Analysis, error)

// Service runs collections on demand.
type Service struct {
	Config       config.Config
	Store        *store.Store // may be nil: nothing is persisted
	MinInterval  time.Duration
	PersistEvery time.Duration
	Timeout      time.Duration // per collection
	Command      string        // recorded on saved snapshots, e.g. "dashboard"

	// Analyze runs one analysis; engine.Analyze by default. Tests replace it.
	Analyze AnalyzeFunc

	now func() time.Time

	mu          sync.Mutex
	cur         *Result
	inflight    chan struct{} // closed when the running collection ends
	lastErr     error
	lastPersist time.Time
	savedID     int64
	saveErr     error // of the last attempt to save
}

// New returns a service with the defaults from the architecture: 2 s
// minimum interval, a snapshot at most every 5 minutes.
func New(cfg config.Config, st *store.Store, command string) *Service {
	return &Service{Config: cfg, Store: st, Command: command,
		MinInterval: 2 * time.Second, PersistEvery: 5 * time.Minute, Timeout: 60 * time.Second,
		Analyze: engine.Analyze, now: time.Now}
}

// CurrentConfig returns the configuration in use.
func (s *Service) CurrentConfig() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Config
}

// SetConfig replaces the configuration (e.g. after the user watches a
// service) and drops the cached result so it takes effect immediately.
func (s *Service) SetConfig(cfg config.Config) {
	s.mu.Lock()
	s.Config, s.cur = cfg, nil
	s.mu.Unlock()
}

// Current returns a result no older than MinInterval, collecting if needed.
func (s *Service) Current(ctx context.Context) (Result, error) {
	for {
		s.mu.Lock()
		if s.cur != nil && s.now().Sub(s.cur.Snap.TakenAt) < s.MinInterval {
			r := *s.cur
			s.mu.Unlock()
			return r, nil
		}
		if s.inflight != nil {
			wait := s.inflight
			s.mu.Unlock()
			select {
			case <-wait:
				s.mu.Lock()
				r, err := s.cur, s.lastErr
				s.mu.Unlock()
				if err != nil {
					return Result{}, err
				}
				if r != nil {
					return *r, nil
				}
				continue
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}
		done := make(chan struct{})
		s.inflight = done
		prev := s.cur
		persist := s.Store != nil && s.now().Sub(s.lastPersist) >= s.PersistEvery
		s.mu.Unlock()

		r, err := s.collect(prev, persist)

		s.mu.Lock()
		s.inflight, s.lastErr = nil, err
		if err == nil {
			s.cur = &r
		}
		close(done)
		s.mu.Unlock()
		return r, err
	}
}

// collect runs one analysis, detached from any single request's context so
// that one cancelled request cannot fail the others waiting on it.
func (s *Service) collect(prev *Result, persist bool) (Result, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.Timeout)
	defer cancel()

	opts := engine.Options{CPU: true}
	if !persist && prev != nil {
		opts.Reuse = &prev.Snap // walk directories and projects only when saving
	}
	cfg := s.CurrentConfig()
	a, err := s.Analyze(ctx, cfg, s.Store, s.Command, opts)
	if err != nil {
		return Result{}, err
	}
	r := Result{Analysis: a}
	if persist {
		id, err := s.Store.SaveSnapshot(ctx, a.Snap)
		if err == nil {
			// Retention failure must not hide live data; it is retried next save.
			_, _ = s.Store.ApplyRetention(ctx, engine.Retention(cfg), s.now())
		}
		s.mu.Lock()
		s.lastPersist, s.saveErr = s.now(), err
		if err == nil {
			s.savedID = id
		}
		s.mu.Unlock()
		r.SnapshotID = id
	}
	s.mu.Lock()
	r.SavedID = s.savedID
	saveErr := s.saveErr
	s.mu.Unlock()
	if saveErr != nil {
		// A full disk is when live data matters most: show it, and say that
		// history has a gap.
		r.Snap.Runs = append(slices.Clip(r.Snap.Runs), domain.CollectorRun{Collector: "history", Status: domain.RunFailed,
			FailKind: domain.WarnUnavailable, Error: "snapshot not saved: " + saveErr.Error(), StartedAt: s.now()})
	}
	return r, nil
}

// Invalidate drops the cached result so the next request collects fresh
// data, e.g. right after an action changed the machine.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.cur = nil
	s.mu.Unlock()
}
