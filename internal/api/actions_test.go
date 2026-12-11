package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/launch"
)

type apiFakeOS struct{ signaled []int }

func (f *apiFakeOS) Identity(pid int) (int64, int, string, error) {
	for _, p := range f.signaled {
		if p == pid {
			return 0, 0, "", syscall.ESRCH // exited after the signal
		}
	}
	return startMs, 501, "node", nil
}
func (f *apiFakeOS) Signal(pid int, _ syscall.Signal) error {
	f.signaled = append(f.signaled, pid)
	return nil
}
func (f *apiFakeOS) Self() (int, int, int) { return 1, 1, 501 }

var startMs int64

func post(t *testing.T, url, contentType string, body any) (*http.Response, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", url, bytes.NewReader(b))
	req.Header.Set(TokenHeader, "secret-token")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(out)
}

func TestActionsFlow(t *testing.T) {
	s, base := startServer(t)
	fos := &apiFakeOS{}
	s.Planner = &actions.Planner{Engine: actions.NewEngine(s.Store), OS: fos}

	// The fake analysis has node (PID 42) on port 3000, owned by "you".
	res, err := s.Live.Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	startMs = res.Snap.Processes[0].StartTime.UnixMilli()

	if resp, _ := post(t, base+"/api/v1/actions/preview", "text/plain", actions.Request{Kind: actions.PortFree, Port: 3000}); resp.StatusCode != 415 {
		t.Errorf("non-JSON POST: %d", resp.StatusCode)
	}
	resp, body := post(t, base+"/api/v1/actions/preview", "application/json", actions.Request{Kind: actions.PortFree, Port: 3000})
	if resp.StatusCode != 200 || len(fos.signaled) != 0 {
		t.Fatalf("preview: %d %s (signals %v)", resp.StatusCode, body, fos.signaled)
	}
	var env struct {
		Data actions.Plan `json:"data"`
	}
	json.Unmarshal([]byte(body), &env)
	if !strings.Contains(env.Data.Steps[0], "Stop node (PID 42") {
		t.Fatalf("plan = %+v", env.Data)
	}

	resp, body = post(t, base+"/api/v1/actions/"+env.Data.ID+"/execute", "application/json", struct{}{})
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok": true`) || len(fos.signaled) != 1 {
		t.Fatalf("execute: %d %s", resp.StatusCode, body)
	}
	if resp, _ := post(t, base+"/api/v1/actions/"+env.Data.ID+"/execute", "application/json", struct{}{}); resp.StatusCode != 410 {
		t.Errorf("replayed plan: %d", resp.StatusCode)
	}
	if resp, body := post(t, base+"/api/v1/actions/preview", "application/json", actions.Request{Kind: actions.PortFree, Port: 1}); resp.StatusCode != 409 {
		t.Errorf("refused preview: %d %s", resp.StatusCode, body)
	}
	_, body = do(t, "GET", base+"/api/v1/actions/history", auth)
	if !strings.Contains(body, "Free port 3000") {
		t.Errorf("history: %s", body)
	}
	if resp, _ := post(t, base+"/api/v1/health", "application/json", struct{}{}); resp.StatusCode != 405 {
		t.Errorf("POST to a read-only endpoint: %d", resp.StatusCode)
	}
}

func TestActionsDisabledWithoutPlanner(t *testing.T) {
	_, base := startServer(t)
	if resp, _ := post(t, base+"/api/v1/actions/preview", "application/json", actions.Request{Kind: actions.PortFree, Port: 3000}); resp.StatusCode != 403 {
		t.Errorf("status %d", resp.StatusCode)
	}
}

func TestOpenOnlyKnownProjects(t *testing.T) {
	s, base := startServer(t)
	var opened []string
	openFunc = func(t launch.Target, dir, _ string) (string, error) {
		opened = append(opened, string(t)+" "+dir)
		return "TestApp", nil
	}
	defer func() { openFunc = launch.Open }()
	_ = s

	if resp, _ := post(t, base+"/api/v1/open", "application/json", OpenRequest{Target: launch.Finder, Project: "/etc"}); resp.StatusCode != 404 {
		t.Errorf("arbitrary path: %d", resp.StatusCode)
	}
	if len(opened) != 0 {
		t.Fatal("opened an undiscovered path")
	}
}
