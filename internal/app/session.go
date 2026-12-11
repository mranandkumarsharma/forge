package app

import (
	"context"
	"fmt"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// session holds what every collecting command needs.
type session struct {
	cfg   config.Config
	store *store.Store
}

// openSession loads configuration (defaults if absent; it is not created
// here) and opens the database.
func openSession(ctx context.Context, env *Env, name string) (*session, bool) {
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\n", name, err)
		return nil, false
	}
	l, err := config.Load(paths.ConfigFile)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: %v\nRun 'forge doctor' for details.\n", name, err)
		return nil, false
	}
	st, err := store.Open(ctx, paths.Database)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: opening database: %v\n", name, err)
		return nil, false
	}
	return &session{cfg: l.Config, store: st}, true
}

func (s *session) close() { s.store.Close() }

// save persists the snapshot and applies retention. Output has usually been
// computed already, so a failure is reported on stderr and turns the exit
// code into a failure.
func (s *session) save(ctx context.Context, env *Env, name string, snap store.Snapshot) (int64, bool) {
	id, err := s.store.SaveSnapshot(ctx, snap)
	if err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: snapshot not saved: %v\n", name, err)
		return 0, false
	}
	// Retention failure must not lose the command's result.
	if _, err := s.store.ApplyRetention(ctx, engine.Retention(s.cfg), time.Now()); err != nil {
		fmt.Fprintf(env.Stderr, "forge %s: warning: retention not applied: %v\n", name, err)
	}
	return id, true
}

// exitFor turns collection results into an exit code: failure if nothing
// was collected at all or the snapshot could not be saved.
func exitFor(snap store.Snapshot, saved bool) int {
	if !saved || engine.Failed(snap) {
		return ExitFailure
	}
	return ExitOK
}
