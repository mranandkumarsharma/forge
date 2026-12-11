package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestProjectStates(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t0 := time.UnixMilli(1_700_000_000_000)
	var first, last int64
	for i := 0; i < KeepStates+5; i++ {
		id, err := s.SaveProjectState(ctx, ProjectState{Root: "/a", SavedAt: t0.Add(time.Duration(i) * time.Hour), Source: "up", State: []byte(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = id
		}
		last = id
	}
	if _, err := s.SaveProjectState(ctx, ProjectState{Root: "/b", SavedAt: t0, Source: "mark", State: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	all, err := s.ProjectStates(ctx, "/a")
	if err != nil || len(all) != KeepStates || all[0].ID != last {
		t.Fatalf("%d states, newest %d, %v", len(all), all[0].ID, err)
	}
	if _, err := s.ProjectStateByID(ctx, "/a", first); !errors.Is(err, ErrNotFound) {
		t.Errorf("oldest state kept: %v", err)
	}
	if _, err := s.ProjectStateByID(ctx, "/b", last); !errors.Is(err, ErrNotFound) {
		t.Errorf("state of another project returned: %v", err)
	}
	old := all[5]
	if err := s.ConfirmProjectState(ctx, old.ID, t0.Add(1000*time.Hour), "still good"); err != nil {
		t.Fatal(err)
	}
	if all, _ = s.ProjectStates(ctx, "/a"); all[0].ID != old.ID || all[0].Note != "still good" {
		t.Errorf("confirmed state is not first: %+v", all[0])
	}
}
