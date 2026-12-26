package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/store"
)

func TestHomeAndWatch(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "shop")
	os.MkdirAll(proj, 0o700)
	os.WriteFile(filepath.Join(proj, "package.json"), []byte(`{"scripts":{"dev":"next dev --port 3100"}}`), 0o600)
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pid := 77
	svc := live.New(config.Default(), st, "dashboard")
	svc.Analyze = func(ctx context.Context, cfg config.Config, _ *store.Store, cmd string, _ engine.Options) (engine.Analysis, error) {
		snap := store.Snapshot{TakenAt: time.Now(),
			Projects:  []domain.Project{{Root: proj, Markers: []string{"package.json"}}},
			Processes: []domain.Process{{ProcessKey: domain.ProcessKey{PID: pid, StartTime: time.UnixMilli(5)}, UID: 501, Own: true, Name: "node", Cwd: &proj}},
			Listeners: []domain.Listener{{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3100, PID: &pid}},
		}
		// Simulate the expectation rule so findings attach to the project.
		for _, e := range cfg.Expectations {
			if e.Port == 3200 {
				snap.Findings = append(snap.Findings, domain.Finding{ID: "expectation.not-listening:aaaaaa", RuleID: "expectation.not-listening",
					Severity: domain.SeverityWarning, Subject: domain.EntityRef{Kind: domain.EntityPort, Key: "tcp:3200"}})
			}
		}
		return engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}, nil
	}
	s := &Server{Live: svc, Store: st, Token: "secret-token", ConfigPath: cfgPath}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Serve(ctx, ln)
	base := fmt.Sprintf("http://127.0.0.1:%d", s.Port())

	getHome := func() Home {
		t.Helper()
		_, body := do(t, "GET", base+"/api/v1/home", auth)
		var env struct {
			Data Home `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return env.Data
	}
	h := getHome()
	if len(h.Projects) != 1 {
		t.Fatalf("projects = %+v", h.Projects)
	}
	c := h.Projects[0]
	if !c.Active || c.Name != "shop" || len(c.Suggestions) != 1 || c.Suggestions[0].Port != 3100 || len(c.Processes) != 1 || c.Processes[0].StartTime != 5 {
		t.Fatalf("card = %+v", c)
	}

	// Watch the suggestion, plus a service that is not running.
	for _, wr := range []WatchRequest{{Name: "shop", Port: 3100, Project: proj}, {Name: "shop-api", Port: 3200, Project: proj}} {
		if resp, body := post(t, base+"/api/v1/watch", "application/json", wr); resp.StatusCode != 200 {
			t.Fatalf("watch: %d %s", resp.StatusCode, body)
		}
	}
	l, err := config.Load(cfgPath)
	if err != nil || len(l.Config.Expectations) != 2 {
		t.Fatalf("config on disk: %+v %v", l.Config.Expectations, err)
	}
	c = getHome().Projects[0]
	if len(c.Watching) != 2 || len(c.Suggestions) != 0 || len(c.Findings) != 1 {
		t.Fatalf("after watch: watching=%v suggestions=%v findings=%v", c.Watching, c.Suggestions, c.Findings)
	}
	// The page reads these exact names; Go's decoder would accept others.
	if _, body := do(t, "GET", base+"/api/v1/home", auth); !strings.Contains(strings.Join(strings.Fields(body), ""), `"name":"shop-api","port":3200,"project":`) {
		t.Errorf("watched services in the answer: %s", body)
	}
	if resp, _ := post(t, base+"/api/v1/watch", "application/json", WatchRequest{Name: "shop", Port: 3100}); resp.StatusCode != 409 {
		t.Errorf("duplicate watch: %d", resp.StatusCode)
	}
	if resp, _ := post(t, base+"/api/v1/watch", "application/json", WatchRequest{Name: "shop-api", Remove: true}); resp.StatusCode != 200 {
		t.Errorf("unwatch: %d", resp.StatusCode)
	}
	if c = getHome().Projects[0]; len(c.Watching) != 1 || len(c.Findings) != 0 {
		t.Fatalf("after unwatch: %+v", c)
	}
}
