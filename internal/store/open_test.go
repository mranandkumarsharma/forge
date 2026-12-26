package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The background agent, a dashboard, and a command can all start on the day
// Forge is first installed or updated.
func TestOpenAtTheSameTime(t *testing.T) {
	for range 5 {
		path := filepath.Join(t.TempDir(), "forge.db")
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				s, err := Open(context.Background(), path)
				if err == nil {
					_, err = s.SaveSnapshot(context.Background(), Snapshot{Command: "test"})
					s.Close()
				}
				errs[i] = err
			}()
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("program %d: %v", i, err)
			}
		}
	}
}

// The path is part of a URI for SQLite, where some characters have a meaning.
func TestPathWithSpecialCharacters(t *testing.T) {
	for _, name := range []string{"a b", "50%25 off", "what?mode=memory", "c#sharp", "é"} {
		dir := filepath.Join(t.TempDir(), name)
		path := filepath.Join(dir, "forge.db")
		s, err := Open(context.Background(), path)
		if err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if _, err := s.SaveSnapshot(context.Background(), Snapshot{Command: "test"}); err != nil {
			t.Errorf("%q: %v", name, err)
		}
		s.Close()
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Errorf("%q: the data is not in %s", name, path)
		}
	}
}
