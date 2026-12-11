package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

func TestHistory(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Now().Add(-10 * time.Hour)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	pid := 10
	healthy, avail1, avail2 := "healthy", uint64(8<<30), uint64(6<<30)
	dir := "/tmp/it's a cache" // quote in a path must not break SQL

	snaps := []Snapshot{
		{Command: "health", TakenAt: at(1),
			Host:      &domain.Host{OSVersion: "x", Arch: "arm64", CPUCount: 1, MemTotal: 16 << 30, MemAvailable: &avail1},
			Processes: []domain.Process{{ProcessKey: domain.ProcessKey{PID: 10, StartTime: at(0)}, Name: "node"}},
			Listeners: []domain.Listener{{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: &pid, Source: "kernel"}},
			Docker: &domain.Docker{Engine: domain.DockerEngine{Context: "colima"}, Containers: []domain.Container{
				{ID: "a", Name: "db", State: "running", Health: &healthy}, {ID: "b", Name: "old", State: "exited"}}},
			Dirs:     []domain.DirUsage{{Path: dir, AllocatedBytes: 100, Complete: true}},
			Findings: []domain.Finding{{ID: "disk.low-space:aaaaaa", Severity: "warning", Title: "Low disk"}},
			Runs:     []domain.CollectorRun{{Collector: "ports", Status: domain.RunOK}}},
		{Command: "inspect", TakenAt: at(2), Runs: []domain.CollectorRun{{Collector: "ports", Status: domain.RunFailed}}},
		{Command: "health", TakenAt: at(8),
			Host:      &domain.Host{OSVersion: "x", Arch: "arm64", CPUCount: 1, MemTotal: 16 << 30, MemAvailable: &avail2},
			Listeners: []domain.Listener{{Protocol: domain.TCP, Address: "*", Port: 8080, Source: "kernel"}},
			Docker: &domain.Docker{Engine: domain.DockerEngine{Context: "colima"}, Containers: []domain.Container{
				{ID: "a", Name: "db", State: "exited"}, {ID: "c", Name: "web", State: "running"}}},
			Dirs:     []domain.DirUsage{{Path: dir, AllocatedBytes: 900, Complete: true}},
			Findings: []domain.Finding{{ID: "container.unhealthy:bbbbbb", Severity: "error", Title: "Unhealthy"}},
			Runs:     []domain.CollectorRun{{Collector: "ports", Status: domain.RunOK}}},
	}
	for _, sn := range snaps {
		if _, err := s.SaveSnapshot(ctx, sn); err != nil {
			t.Fatal(err)
		}
	}

	h, err := s.History(ctx, base, at(10))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Snapshots) != 3 || h.LargestGap != 6*time.Hour {
		t.Errorf("snapshots=%d gap=%v", len(h.Snapshots), h.LargestGap)
	}
	kinds := func(c Comparison) map[string]string {
		m := map[string]string{}
		for _, ch := range c.Changes {
			m[ch.Entity] = ch.Kind
		}
		return m
	}
	if got := kinds(h.Containers); got["db"] != "changed" || got["web"] != "added" || got["old"] != "removed" {
		t.Errorf("containers: %+v", h.Containers.Changes)
	}
	// The failed ports run is skipped: compare snapshot 1 to 3.
	if got := kinds(h.Ports); got["tcp 127.0.0.1:3000"] != "removed" || got["tcp *:8080"] != "added" || h.Ports.From.Command != "health" {
		t.Errorf("ports: %+v", h.Ports)
	}
	for _, ch := range h.Ports.Changes {
		if ch.Entity == "tcp 127.0.0.1:3000" && ch.Before != "node (pid 10)" {
			t.Errorf("owner name not resolved: %+v", ch)
		}
		if ch.Entity == "tcp *:8080" && ch.After != "owner unknown" {
			t.Errorf("unknown owner: %+v", ch)
		}
	}
	if got := kinds(h.Findings); got["disk.low-space:aaaaaa"] != "removed" || got["container.unhealthy:bbbbbb"] != "added" {
		t.Errorf("findings: %+v", h.Findings.Changes)
	}
	want := map[string][2]int64{"memory available": {8 << 30, 6 << 30}, "size of " + dir: {100, 900}}
	for _, m := range h.Measures {
		if w, ok := want[m.Name]; ok {
			if m.Before != w[0] || m.After != w[1] {
				t.Errorf("%s: %d -> %d", m.Name, m.Before, m.After)
			}
			delete(want, m.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing measures: %v (got %+v)", want, h.Measures)
	}

	// One snapshot in the window: nothing to compare, no error.
	h, err = s.History(ctx, at(7), at(10))
	if err != nil || len(h.Snapshots) != 1 || h.Containers.From != nil || len(h.Containers.Changes) != 0 {
		t.Fatalf("single snapshot: %+v %v", h, err)
	}
}
