package live

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func fakeService(t *testing.T, st *store.Store, delay time.Duration, calls *atomic.Int32, gotOpts *[]engine.Options) (*Service, *clock) {
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	var mu sync.Mutex
	s := New(config.Default(), st, "dashboard")
	s.now = c.now
	s.Analyze = func(ctx context.Context, cfg config.Config, st *store.Store, cmd string, o engine.Options) (engine.Analysis, error) {
		calls.Add(1)
		if gotOpts != nil {
			mu.Lock()
			*gotOpts = append(*gotOpts, o)
			mu.Unlock()
		}
		time.Sleep(delay)
		return engine.Analysis{Snap: store.Snapshot{Command: cmd, TakenAt: c.now(),
			Dirs: []domain.DirUsage{{Path: "/d", AllocatedBytes: uint64(calls.Load()), Complete: true}}}}, nil
	}
	return s, c
}

func TestCachesWithinInterval(t *testing.T) {
	var calls atomic.Int32
	s, c := fakeService(t, nil, 0, &calls, nil)
	ctx := context.Background()
	s.Current(ctx)
	s.Current(ctx)
	c.add(time.Second)
	s.Current(ctx)
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 within interval", calls.Load())
	}
	c.add(2 * time.Second)
	s.Current(ctx)
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 after interval", calls.Load())
	}
}

func TestConcurrentRequestsShareOneCollection(t *testing.T) {
	var calls atomic.Int32
	s, _ := fakeService(t, nil, 50*time.Millisecond, &calls, nil)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Current(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestCancelledWaiterDoesNotFailOthers(t *testing.T) {
	var calls atomic.Int32
	s, _ := fakeService(t, nil, 50*time.Millisecond, &calls, nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	var wg sync.WaitGroup
	wg.Add(1)
	var otherErr error
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		_, otherErr = s.Current(context.Background())
	}()
	s.Current(ctx) // starts the collection; its own cancellation is ignored
	wg.Wait()
	if otherErr != nil {
		t.Fatalf("other request failed: %v", otherErr)
	}
}

func TestPersistsAtMostEveryPeriodAndReusesWalks(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var calls atomic.Int32
	var opts []engine.Options
	s, c := fakeService(t, st, 0, &calls, &opts)
	ctx := context.Background()

	r1, _ := s.Current(ctx) // first: saved, dirs measured
	c.add(3 * time.Second)
	r2, _ := s.Current(ctx) // not saved, dirs reused
	c.add(5 * time.Minute)
	r3, _ := s.Current(ctx) // saved again

	if r1.SnapshotID == 0 || r2.SnapshotID != 0 || r3.SnapshotID == 0 || r2.SavedID != r1.SnapshotID {
		t.Fatalf("ids: %d %d(saved %d) %d", r1.SnapshotID, r2.SnapshotID, r2.SavedID, r3.SnapshotID)
	}
	if opts[0].Reuse != nil || opts[1].Reuse == nil || opts[2].Reuse != nil {
		t.Fatalf("reuse = %v %v %v", opts[0].Reuse, opts[1].Reuse, opts[2].Reuse)
	}
	if len(opts[1].Reuse.Dirs) != 1 {
		t.Fatalf("previous directories not offered for reuse: %+v", opts[1].Reuse.Dirs)
	}
	var n int
	st.DB().QueryRow(`SELECT COUNT(*) FROM snapshots WHERE command = 'dashboard'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d snapshots saved, want 2", n)
	}
}

func TestErrorIsReturnedAndRetried(t *testing.T) {
	s := New(config.Default(), nil, "dashboard")
	fail := true
	s.Analyze = func(ctx context.Context, cfg config.Config, st *store.Store, cmd string, o engine.Options) (engine.Analysis, error) {
		if fail {
			return engine.Analysis{}, errors.New("boom")
		}
		return engine.Analysis{Snap: store.Snapshot{TakenAt: time.Now()}}, nil
	}
	if _, err := s.Current(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	fail = false
	if _, err := s.Current(context.Background()); err != nil {
		t.Fatalf("not retried: %v", err)
	}
}
