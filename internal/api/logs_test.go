package api

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/runner"
)

func TestLogs(t *testing.T) {
	s, base := startServer(t)
	dir := t.TempDir()
	s.Runner = &runner.Runner{LogDir: dir, Registry: filepath.Join(dir, "started.json")}
	s.ContainerLogs = func(_ context.Context, id string, tail int) (string, error) {
		return "container " + id + " says hi\n", nil
	}

	_, body := do(t, "GET", base+"/api/v1/logs?container=c1", auth)
	if !strings.Contains(body, "container c1 says hi") {
		t.Errorf("container logs: %s", body)
	}
	resp, body := do(t, "GET", base+"/api/v1/logs?pid=4242", auth)
	if resp.StatusCode != 404 || !strings.Contains(body, "only show output of processes it started") {
		t.Errorf("unknown pid: %d %s", resp.StatusCode, body)
	}
	// A process Forge started: its log is readable by runnable ID and PID.
	logPath := filepath.Join(dir, "web-dev.log")
	os.WriteFile(logPath, []byte("\x1b[32mready\x1b[0m on :3000\n"), 0o600)
	os.WriteFile(s.Runner.Registry, []byte(`[{"pid": 777, "runnable_id": "r1", "log": "`+logPath+`"}]`), 0o600)
	for _, q := range []string{"runnable=r1", "pid=777"} {
		_, body := do(t, "GET", base+"/api/v1/logs?"+q, auth)
		if !strings.Contains(body, "ready on :3000") || strings.Contains(body, `\u001b`) {
			t.Errorf("%s: %s", q, body)
		}
	}
	if resp, _ := do(t, "GET", base+"/api/v1/logs", auth); resp.StatusCode != 400 {
		t.Errorf("no selector: %d", resp.StatusCode)
	}
}
