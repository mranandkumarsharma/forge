package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// ---- context resolution ----

func writeContext(t *testing.T, cfgDir, name, host string) {
	t.Helper()
	sum := sha256.Sum256([]byte(name))
	dir := filepath.Join(cfgDir, "contexts", "meta", hex.EncodeToString(sum[:]))
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "meta.json"), []byte(`{"Name":"`+name+`","Endpoints":{"docker":{"Host":"`+host+`"}}}`), 0o600)
}

func TestResolve(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".docker")
	os.MkdirAll(cfg, 0o700)
	writeContext(t, cfg, "colima", "unix:///Users/me/.colima/default/docker.sock")
	vars := map[string]string{}
	e := env{getenv: func(k string) string { return vars[k] }, home: home}

	check := func(name, wantCtx, wantHost string) {
		t.Helper()
		ep, err := resolve(e)
		if err != nil || ep.Context != wantCtx || ep.Host != wantHost {
			t.Errorf("%s: got %+v, %v; want %s %s", name, ep, err, wantCtx, wantHost)
		}
	}
	check("no config", "default", defaultHost)

	os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"auths":{},"currentContext":"colima"}`), 0o600)
	check("currentContext", "colima", "unix:///Users/me/.colima/default/docker.sock")

	vars["DOCKER_CONTEXT"] = "default"
	check("DOCKER_CONTEXT overrides config", "default", defaultHost)

	vars["DOCKER_HOST"] = "unix:///tmp/x.sock"
	check("DOCKER_HOST wins", "DOCKER_HOST", "unix:///tmp/x.sock")

	vars = map[string]string{"DOCKER_CONTEXT": "missing"}
	if _, err := resolve(e); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("missing context: err = %v", err)
	}
}

// ---- fake engine ----

type fakeEngine struct {
	mu      sync.Mutex
	methods []string
	routes  map[string]string // path (with query) -> JSON body
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.methods = append(f.methods, r.Method)
	f.mu.Unlock()
	body, ok := f.routes[r.URL.RequestURI()]
	if !ok {
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(body))
}

// startEngine serves f on a unix socket. macOS limits socket paths to 104
// bytes, so the socket lives in a short temp dir.
func startEngine(t *testing.T, f *fakeEngine) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock
}

const containersJSON = `[
 {"Id":"aaa111","Names":["/web-1"],"Image":"nginx:1.27","State":"running","Status":"Up 5 minutes (healthy)","Created":1700000000,
  "Labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"web","com.docker.compose.project.working_dir":"/Users/me/code/shop"},
  "Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"},{"IP":"::","PrivatePort":80,"PublicPort":8080,"Type":"tcp"},{"PrivatePort":443,"Type":"tcp"}],
  "Mounts":[{"Type":"bind","Source":"/Users/me/code/shop/conf","Destination":"/etc/nginx/conf.d","RW":false},
            {"Type":"volume","Name":"shop_data","Source":"/var/lib/docker/volumes/shop_data/_data","Destination":"/data","RW":true}]},
 {"Id":"bbb222","Names":["/db"],"Image":"postgres:17","State":"exited","Status":"Exited (1) 2 hours ago","Created":1700000001,"Labels":{},"Ports":[],"Mounts":[]},
 {"Id":"ccc333","Names":["/cache"],"Image":"redis:7","State":"running","Status":"Up 1 minute","Created":1700000002,"Labels":{},"Ports":[{"IP":"127.0.0.1","PrivatePort":6379,"PublicPort":6379,"Type":"tcp"}],"Mounts":[]}
]`

func engine() *fakeEngine {
	return &fakeEngine{routes: map[string]string{
		"/version":                `{"Version":"27.4.0","ApiVersion":"1.47"}`,
		"/info":                   `{"OperatingSystem":"Ubuntu 24.04 LTS","Name":"colima"}`,
		"/containers/json?all=1":  containersJSON,
		"/containers/aaa111/json": `{"State":{"Health":{"Status":"healthy"}},"Config":{"Env":["SECRET=hunter2"]}}`,
		"/containers/ccc333/json": `{"State":{}}`,
		"/images/json":            `[{"Id":"sha256:1","RepoTags":["nginx:1.27"],"Size":200000000,"Created":1},{"Id":"sha256:2","RepoTags":["<none>:<none>"],"Size":5,"Created":2}]`,
		"/volumes":                `{"Volumes":[{"Name":"shop_data","Driver":"local","Labels":{"com.docker.compose.project":"shop"}}]}`,
	}}
}

func collectorFor(sock, context string) *Collector {
	return &Collector{resolve: func() (Endpoint, error) { return Endpoint{Context: context, Host: "unix://" + sock}, nil }}
}

func TestCollect(t *testing.T) {
	f := engine()
	sock := startEngine(t, f)
	d, warns, err := collectorFor(sock, "colima").Collect(context.Background())
	if err != nil || len(warns) != 0 {
		t.Fatalf("err=%v warns=%v", err, warns)
	}
	if d.Engine.Kind != "colima" || d.Engine.Version != "27.4.0" || d.Engine.Context != "colima" {
		t.Errorf("engine = %+v", d.Engine)
	}
	if len(d.Containers) != 3 || d.Containers[0].Name != "cache" {
		t.Fatalf("containers not sorted by name: %+v", d.Containers)
	}
	var web domain.Container
	for _, c := range d.Containers {
		if c.Name == "web-1" {
			web = c
		}
	}
	if web.Health == nil || *web.Health != "healthy" || web.ComposeProject != "shop" || web.ComposeWorkingDir != "/Users/me/code/shop" {
		t.Errorf("web = %+v", web)
	}
	if len(web.Ports) != 2 || web.Ports[0].HostPort != 8080 { // IPv4+IPv6 bindings, unpublished 443 dropped
		t.Errorf("ports = %+v", web.Ports)
	}
	if web.Mounts[1].Source != "shop_data" {
		t.Errorf("volume mount should show the volume name: %+v", web.Mounts[1])
	}
	if d.Containers[0].Health != nil {
		t.Error("container without health check must have nil health")
	}
	if len(d.Images) != 2 || d.Images[1].Tags != nil {
		t.Errorf("images = %+v", d.Images)
	}
	if len(d.Volumes) != 1 || d.Volumes[0].ComposeProject != "shop" {
		t.Errorf("volumes = %+v", d.Volumes)
	}
	for _, m := range f.methods {
		if m != http.MethodGet {
			t.Fatalf("Forge sent %s: only GET is allowed", m)
		}
	}
}

func TestPartialFailuresAreWarnings(t *testing.T) {
	f := engine()
	delete(f.routes, "/images/json")
	delete(f.routes, "/containers/aaa111/json")
	d, warns, err := collectorFor(startEngine(t, f), "colima").Collect(context.Background())
	if err != nil || len(d.Containers) != 3 {
		t.Fatalf("err=%v", err)
	}
	if len(warns) != 2 {
		t.Errorf("warns = %+v", warns)
	}
}

func TestEngineNotRunning(t *testing.T) {
	c := collectorFor(filepath.Join(t.TempDir(), "nope.sock"), "colima")
	if _, _, err := c.Collect(context.Background()); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnsupportedEndpoint(t *testing.T) {
	c := &Collector{resolve: func() (Endpoint, error) { return Endpoint{Context: "remote", Host: "tcp://10.0.0.5:2376"}, nil }}
	if _, _, err := c.Collect(context.Background()); !errors.Is(err, domain.ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func TestEngineKind(t *testing.T) {
	cases := []struct {
		ep   Endpoint
		info apiInfo
		want string
	}{
		{Endpoint{"desktop-linux", "unix:///Users/me/.docker/run/docker.sock"}, apiInfo{OperatingSystem: "Docker Desktop"}, "docker-desktop"},
		{Endpoint{"colima-dev", "unix:///x"}, apiInfo{}, "colima"},
		{Endpoint{"default", "unix:///Users/me/.colima/default/docker.sock"}, apiInfo{}, "colima"},
		{Endpoint{"default", defaultHost}, apiInfo{OperatingSystem: "Ubuntu"}, "other"},
	}
	for _, c := range cases {
		if got := engineKind(c.ep, c.info); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.ep, got, c.want)
		}
	}
}

func TestOtherEngineSockets(t *testing.T) {
	home, err := os.MkdirTemp("", "fh")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	os.MkdirAll(filepath.Join(home, ".colima", "default"), 0o700)
	sock := filepath.Join(home, ".colima", "default", "docker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// A regular file at a known path is not a socket.
	os.MkdirAll(filepath.Join(home, ".docker", "run"), 0o700)
	os.WriteFile(filepath.Join(home, ".docker", "run", "docker.sock"), nil, 0o600)

	if got := otherEngineSockets(home, "/var/run/docker.sock"); len(got) != 1 || got[0] != sock {
		t.Errorf("got %v", got)
	}
	if got := otherEngineSockets(home, sock); len(got) != 0 {
		t.Errorf("active socket listed as other: %v", got)
	}
}

// An engine that accepts connections but never answers must not hang Forge:
// the collector honors its context deadline.
func TestHungEngineTimesOut(t *testing.T) {
	dir, _ := os.MkdirTemp("", "fd")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // hold the connection open, say nothing
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err = collectorFor(sock, "colima").Collect(ctx)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
}

// An engine that stops mid-response (Docker quitting during collection)
// yields an error, not a crash or partial data presented as complete.
func TestEngineDropsConnection(t *testing.T) {
	dir, _ := os.MkdirTemp("", "fd")
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 500\r\n\r\n{\"Version\":\"27"))
			c.Close()
		}
	}()
	if _, _, err := collectorFor(sock, "colima").Collect(context.Background()); err == nil {
		t.Fatal("truncated response accepted")
	}
}

func TestDemux(t *testing.T) {
	frame := func(stream byte, s string) []byte {
		h := []byte{stream, 0, 0, 0, 0, 0, 0, byte(len(s))}
		return append(h, s...)
	}
	b := append(frame(1, "hello\n"), frame(2, "oops\n")...)
	if got := Demux(b); got != "hello\noops\n" {
		t.Errorf("multiplexed = %q", got)
	}
	if got := Demux([]byte("tty output\n")); got != "tty output\n" {
		t.Errorf("tty = %q", got)
	}
}

func TestDemuxOfACutStream(t *testing.T) {
	frame := func(s string) []byte { return append([]byte{1, 0, 0, 0, 0, 0, 0, byte(len(s))}, s...) }
	whole := append(frame("first\n"), frame("second line\n")...)
	if got := Demux(whole[:len(whole)-6]); got != "first\nsecond" {
		t.Errorf("cut inside a frame: %q", got)
	}
	if got := Demux(append(frame("first\n"), 2, 0, 0)); got != "first\n" {
		t.Errorf("cut inside a header: %q", got)
	}
	if got := Demux([]byte("plain terminal output\n")); got != "plain terminal output\n" {
		t.Errorf("terminal output: %q", got)
	}
	if got := Demux(append(frame(""), frame("x")...)); got != "x" {
		t.Errorf("empty first frame: %q", got)
	}
}

// "No longer exists" is only true when the engine says so.
func TestContainerExists(t *testing.T) {
	sock := startEngine(t, &fakeEngine{routes: map[string]string{"/containers/aaa/json": `{"Id":"aaa"}`}})
	c := &Control{resolve: func() (Endpoint, error) { return Endpoint{Host: "unix://" + sock}, nil }}
	if ok, err := c.ContainerExists(context.Background(), "aaa"); !ok || err != nil {
		t.Errorf("existing container: %v %v", ok, err)
	}
	if ok, err := c.ContainerExists(context.Background(), "bbb"); ok || err != nil {
		t.Errorf("missing container: %v %v", ok, err)
	}
	gone := &Control{resolve: func() (Endpoint, error) { return Endpoint{Host: "unix://" + sock + "x"}, nil }}
	if _, err := gone.ContainerExists(context.Background(), "aaa"); err == nil {
		t.Error("a stopped engine was reported as a missing container")
	}
}

func TestContainerLogsArePlainText(t *testing.T) {
	sock := startEngine(t, &fakeEngine{routes: map[string]string{"/containers/aaa/logs?stderr=1&stdout=1&tail=5": "\x1b[32mready\x1b[0m\x1b]0;x\x07\r\n"}})
	c := &Control{resolve: func() (Endpoint, error) { return Endpoint{Host: "unix://" + sock}, nil }}
	if got, err := c.ContainerLogs(context.Background(), "aaa", 5); err != nil || got != "ready\n" {
		t.Errorf("logs = %q, %v", got, err)
	}
}
