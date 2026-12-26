package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/store"
	"github.com/mranandkumarsharma/forge/internal/webui"
)

// startServer runs a server backed by a fake analysis and a real store.
func startServer(t *testing.T, mods ...func(*Server)) (*Server, string) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "forge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	pid := 42
	svc := live.New(config.Default(), st, "dashboard")
	svc.Analyze = func(ctx context.Context, cfg config.Config, s *store.Store, cmd string, o engine.Options) (engine.Analysis, error) {
		snap := store.Snapshot{Command: cmd, TakenAt: time.Now(),
			Processes: []domain.Process{{ProcessKey: domain.ProcessKey{PID: 42, StartTime: time.Now()}, UID: 501, Name: "node", Own: true}},
			Listeners: []domain.Listener{{Protocol: domain.TCP, Address: "127.0.0.1", Port: 3000, PID: &pid, Source: "kernel"}},
			Findings:  []domain.Finding{{ID: "disk.low-space:abcdef", RuleID: "disk.low-space", Severity: "warning", Title: "Low disk", Confidence: "high"}},
		}
		return engine.Analysis{Snap: snap, Graph: engine.Correlate(snap)}, nil
	}
	s := &Server{Live: svc, Store: st, Token: "secret-token", Version: "test"}
	for _, m := range mods {
		m(s)
	}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return s, fmt.Sprintf("http://127.0.0.1:%d", s.Port())
}

func do(t *testing.T, method, url string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

var auth = map[string]string{TokenHeader: "secret-token"}

func TestSecurity(t *testing.T) {
	s, base := startServer(t)
	cases := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
		want   int
	}{
		{"no token", "GET", "/api/v1/health", nil, 401},
		{"wrong token", "GET", "/api/v1/health", map[string]string{TokenHeader: "nope"}, 401},
		{"token in query is not accepted", "GET", "/api/v1/health?token=secret-token", nil, 401},
		{"DNS rebinding host", "GET", "/api/v1/health", map[string]string{TokenHeader: "secret-token", "Host": "evil.example:" + fmt.Sprint(s.Port())}, 403},
		{"wrong port in host", "GET", "/api/v1/health", map[string]string{TokenHeader: "secret-token", "Host": "127.0.0.1:1"}, 403},
		{"POST to read-only endpoint", "POST", "/api/v1/health", auth, 405},
		{"PUT rejected", "PUT", "/api/v1/actions/preview", auth, 405},
		{"DELETE rejected", "DELETE", "/api/v1/findings/x", auth, 405},
		{"static page needs no token", "GET", "/", nil, 200},
		{"localhost host accepted", "GET", "/api/v1/status", map[string]string{TokenHeader: "secret-token", "Host": "localhost:" + fmt.Sprint(s.Port())}, 200},
		{"unknown endpoint", "GET", "/api/v1/nope", auth, 404},
	}
	for _, c := range cases {
		resp, body := do(t, c.method, base+c.path, c.hdr)
		if resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d (%s)", c.name, resp.StatusCode, c.want, body)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: CORS header present", c.name)
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
			t.Errorf("%s: missing CSP", c.name)
		}
	}
}

func TestListensOnLoopbackOnly(t *testing.T) {
	s := &Server{}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if addr := ln.Addr().String(); !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("bound to %s", addr)
	}
}

func envelope(t *testing.T, body string) (string, map[string]any) {
	t.Helper()
	var env struct {
		SchemaVersion int            `json:"schema_version"`
		Command       string         `json:"command"`
		Data          map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil || env.SchemaVersion != 1 {
		t.Fatalf("bad envelope: %v\n%s", err, body)
	}
	return env.Command, env.Data
}

func TestEndpointsMatchCLIDocuments(t *testing.T) {
	_, base := startServer(t)
	for _, ep := range []string{"inspect", "processes", "ports", "docker", "disk", "projects", "health", "status"} {
		resp, body := do(t, "GET", base+"/api/v1/"+ep, auth)
		if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %s", ep, resp.StatusCode, body)
			continue
		}
		if cmd, _ := envelope(t, body); cmd != ep {
			t.Errorf("%s: command %q", ep, cmd)
		}
	}
	_, body := do(t, "GET", base+"/api/v1/ports?port=3000", auth)
	_, data := envelope(t, body)
	ls := data["listeners"].([]any)
	if len(ls) != 1 || ls[0].(map[string]any)["process_name"] != "node" {
		t.Errorf("ports: %v", data)
	}
	if resp, _ := do(t, "GET", base+"/api/v1/ports?port=99999", auth); resp.StatusCode != 400 {
		t.Errorf("bad port param: %d", resp.StatusCode)
	}
}

func TestFindingAndHistoryFromStore(t *testing.T) {
	_, base := startServer(t)
	do(t, "GET", base+"/api/v1/health", auth) // first live collection is persisted
	resp, body := do(t, "GET", base+"/api/v1/findings/abcdef", auth)
	if resp.StatusCode != 200 || !strings.Contains(body, "Low disk") {
		t.Fatalf("finding: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", base+"/api/v1/findings/000000", auth); resp.StatusCode != 404 {
		t.Errorf("missing finding: %d", resp.StatusCode)
	}
	resp, body = do(t, "GET", base+"/api/v1/history?since=1h", auth)
	if resp.StatusCode != 200 || !strings.Contains(body, `"snapshots"`) {
		t.Fatalf("history: %d %s", resp.StatusCode, body)
	}
	resp, body = do(t, "GET", base+"/api/v1/series?metric=findings&since=1h", auth)
	if resp.StatusCode != 200 || !strings.Contains(body, `"points"`) {
		t.Fatalf("series: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", base+"/api/v1/series?metric=nope", auth); resp.StatusCode != 400 {
		t.Errorf("unknown metric: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "GET", base+"/api/v1/history?since=later", auth); resp.StatusCode != 400 {
		t.Errorf("bad since: %d", resp.StatusCode)
	}
}

func TestStaticPages(t *testing.T) {
	_, base := startServer(t)
	resp, body := do(t, "GET", base+"/some/route", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, built := webui.FS(); built {
		// Single-page app: unknown paths serve index.html; no token needed.
		if !strings.Contains(body, `<div id="root">`) {
			t.Errorf("index.html not served for an app route: %s", body)
		}
	} else if !strings.Contains(body, "Forge dashboard") {
		t.Errorf("fallback page not served: %s", body)
	}
}

func TestParseSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"7d": 7 * 24 * time.Hour, "90m": 90 * time.Minute} {
		if got, err := ParseSince(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0d", "-1h", "soon"} {
		if _, err := ParseSince(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}
