// Package api serves Forge's read-only local HTTP API and the web dashboard.
//
// Security (architecture.md section 9a):
//   - listens on 127.0.0.1 only;
//   - every /api request needs the per-run token (X-Forge-Token header);
//   - requests with an unexpected Host header are rejected (DNS rebinding);
//   - GET and HEAD only; no CORS headers; strict Content-Security-Policy.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/cleanup"
	"github.com/mranandkumarsharma/forge/internal/launch"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/report"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/store"
	"github.com/mranandkumarsharma/forge/internal/webui"
)

// TokenHeader carries the session token on API requests.
const TokenHeader = "X-Forge-Token"

// NewToken returns a random 256-bit token.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Server is the dashboard HTTP server.
type Server struct {
	Live    *live.Service
	Store   *store.Store
	Token   string
	Version string
	// Planner previews and executes actions; nil makes the API read-only.
	Planner *actions.Planner
	// ConfigPath enables watching suggested services from the UI.
	ConfigPath string
	// Scanner finds cleanup candidates; nil disables cleanup.
	Scanner *cleanup.Scanner
	// Runner knows the processes Forge started and their log files.
	Runner *runner.Runner
	// ContainerLogs reads container output; nil disables container logs.
	ContainerLogs func(ctx context.Context, id string, tail int) (string, error)

	caches homeCaches

	port int // set by Listen; used for Host validation

	writeTimeout time.Duration // per answer; 0 means 90 s
}

// Listen binds 127.0.0.1:port (0 picks a free port).
func (s *Server) Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	return ln, nil
}

// Port is the bound port.
func (s *Server) Port() int { return s.port }

// Serve runs until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	timeout := s.writeTimeout
	if timeout == 0 {
		timeout = 90 * time.Second // a cold collection can take a few seconds
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      timeout,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Handler returns the full handler with security checks applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/status", s.status)
	mux.HandleFunc("GET /api/v1/inspect", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		top, err := intParam(r, "top", 10, 1, 1000)
		return "inspect", report.BuildInspect(res.Snap, &res.Graph, res.SnapshotID, top), err
	}))
	mux.HandleFunc("GET /api/v1/processes", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		return "processes", report.BuildProcesses(res.Snap, res.Graph, res.SnapshotID), nil
	}))
	mux.HandleFunc("GET /api/v1/ports", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		port, err := intParam(r, "port", 0, 0, 65535)
		return "ports", report.BuildPorts(res.Snap, &res.Graph, res.SnapshotID, r.URL.Query().Get("udp") == "1", port), err
	}))
	mux.HandleFunc("GET /api/v1/docker", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		return "docker", report.BuildDocker(res.Snap, res.SnapshotID), nil
	}))
	mux.HandleFunc("GET /api/v1/disk", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		return "disk", report.BuildDisk(res.Snap, res.SnapshotID), nil
	}))
	mux.HandleFunc("GET /api/v1/projects", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		return "projects", report.BuildProjects(res.Snap, res.Graph, res.SnapshotID, s.Live.CurrentConfig().Projects.Roots, r.URL.Query().Get("active") == "1"), nil
	}))
	mux.HandleFunc("GET /api/v1/health", s.live(func(r *http.Request, res live.Result) (string, any, error) {
		return "health", report.BuildHealth(res.Snap, res.SnapshotID, s.Live.CurrentConfig()), nil
	}))
	mux.HandleFunc("GET /api/v1/findings/{id}", s.finding)
	mux.HandleFunc("GET /api/v1/history", s.history)
	mux.HandleFunc("GET /api/v1/series", s.series)
	mux.HandleFunc("POST /api/v1/actions/preview", s.previewAction)
	mux.HandleFunc("POST /api/v1/actions/{id}/execute", s.executeAction)
	mux.HandleFunc("GET /api/v1/actions/history", s.actionHistory)
	mux.HandleFunc("POST /api/v1/open", s.open)
	mux.HandleFunc("GET /api/v1/home", s.home)
	mux.HandleFunc("POST /api/v1/watch", s.watch)
	mux.HandleFunc("POST /api/v1/cleanup/scan", s.cleanupScan)
	mux.HandleFunc("GET /api/v1/cleanup", s.cleanupLast)
	mux.HandleFunc("GET /api/v1/logs", s.logs)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})
	mux.Handle("/", s.static())
	return s.secure(mux)
}

// secure applies the checks every request must pass.
func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")

		if !s.allowedHost(r.Host) {
			writeError(w, http.StatusForbidden, "unexpected Host header")
			return
		}
		post := r.Method == http.MethodPost && postAllowed(r.URL.Path)
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !post {
			h.Set("Allow", "GET, HEAD")
			writeError(w, http.StatusMethodNotAllowed, "only GET, plus POST to action endpoints")
			return
		}
		if post && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "POST bodies must be application/json")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
			got := r.Header.Get(TokenHeader)
			if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				writeError(w, http.StatusUnauthorized, "missing or wrong "+TokenHeader)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// postAllowed lists the only paths that accept POST: actions (preview,
// execute) and opening a project in an app.
func postAllowed(path string) bool {
	return path == "/api/v1/actions/preview" || path == "/api/v1/open" || path == "/api/v1/watch" || path == "/api/v1/cleanup/scan" ||
		(strings.HasPrefix(path, "/api/v1/actions/") && strings.HasSuffix(path, "/execute"))
}

// allowedHost accepts only the loopback names for the bound port, which
// defeats DNS-rebinding attacks from web pages.
func (s *Server) allowedHost(host string) bool {
	p := strconv.Itoa(s.port)
	return host == "127.0.0.1:"+p || host == "localhost:"+p
}

func (s *Server) static() http.Handler {
	files, built := webui.FS()
	if !built {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, webui.NotBuilt)
		})
	}
	fileServer := http.FileServer(http.FS(files))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Single-page app: unknown paths serve index.html.
		if _, err := fs.Stat(files, strings.TrimPrefix(r.URL.Path, "/")); err != nil || r.URL.Path == "/" {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, r)
	})
}

type liveView func(r *http.Request, res live.Result) (command string, doc any, err error)

func (s *Server) live(view liveView) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Live.Current(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "collection failed: "+err.Error())
			return
		}
		cmd, doc, err := view(r, res)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeDoc(w, cmd, doc)
	}
}

// Status describes the running dashboard.
type Status struct {
	Version         string `json:"version"`
	MinIntervalMS   int64  `json:"min_interval_ms"`
	PersistEveryMS  int64  `json:"persist_every_ms"`
	ExpectationsSet int    `json:"expectations_configured"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeDoc(w, "status", Status{Version: s.Version, MinIntervalMS: s.Live.MinInterval.Milliseconds(),
		PersistEveryMS: s.Live.PersistEvery.Milliseconds(), ExpectationsSet: len(s.Live.CurrentConfig().Expectations)})
}

func (s *Server) finding(w http.ResponseWriter, r *http.Request) {
	id, err := s.Store.ResolveFindingID(r.Context(), r.PathValue("id"))
	if err == nil {
		var f store.StoredFinding
		if f, err = s.Store.LatestFinding(r.Context(), id); err == nil {
			writeDoc(w, "explain", f)
			return
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	since := 24 * time.Hour
	if v := r.URL.Query().Get("since"); v != "" {
		d, err := ParseSince(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		since = d
	}
	now := time.Now()
	h, err := s.Store.History(r.Context(), now.Add(-since), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeDoc(w, "history", h)
}

// series serves one metric over a window, at most 300 points.
func (s *Server) series(w http.ResponseWriter, r *http.Request) {
	since := 24 * time.Hour
	if v := r.URL.Query().Get("since"); v != "" {
		d, err := ParseSince(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		since = d
	}
	now := time.Now()
	metric := r.URL.Query().Get("metric")
	var sr store.Series
	var err error
	if kind, ok := strings.CutPrefix(metric, "project_"); ok {
		sr, err = s.Store.ProjectSeries(r.Context(), r.URL.Query().Get("project"), kind, now.Add(-since), now, 300)
	} else {
		sr, err = s.Store.Series(r.Context(), metric, now.Add(-since), now, 300)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeDoc(w, "series", sr)
}

func (s *Server) previewAction(w http.ResponseWriter, r *http.Request) {
	if s.Planner == nil {
		writeError(w, http.StatusForbidden, "actions are disabled")
		return
	}
	var req actions.Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	res, err := s.Live.Current(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "collection failed: "+err.Error())
		return
	}
	plan, err := s.Planner.Preview(r.Context(), req, res)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeDoc(w, "action-preview", plan)
}

func (s *Server) executeAction(w http.ResponseWriter, r *http.Request) {
	if s.Planner == nil {
		writeError(w, http.StatusForbidden, "actions are disabled")
		return
	}
	// The plan's steps have their own limits; removing Docker images or
	// starting services can take longer than an ordinary answer may.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	res, err := s.Planner.Execute(r.Context(), r.PathValue("id"))
	if err != nil {
		writeActionError(w, err)
		return
	}
	s.Live.Invalidate() // show the new state on the next refresh
	writeDoc(w, "action-result", res)
}

func (s *Server) actionHistory(w http.ResponseWriter, r *http.Request) {
	h, err := s.Store.ActionHistory(r.Context(), 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeDoc(w, "action-history", h)
}

func writeActionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, actions.ErrUnknownPlan):
		writeError(w, http.StatusGone, err.Error())
	case errors.Is(err, actions.ErrRefused):
		writeError(w, http.StatusConflict, strings.TrimPrefix(err.Error(), "refused: "))
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// cleanupScan measures cleanup candidates (read-only; may take seconds).
func (s *Server) cleanupScan(w http.ResponseWriter, r *http.Request) {
	if s.Scanner == nil {
		writeError(w, http.StatusForbidden, "cleanup is disabled")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{}) // a scan has its own limits
	res, err := s.Live.Current(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	active := map[string]bool{}
	for _, l := range res.Graph.ProcessProject {
		active[l.Root] = true
	}
	writeDoc(w, "cleanup", s.Scanner.Run(r.Context(), res.Snap.Projects, active, res.Snap.Docker))
}

func (s *Server) cleanupLast(w http.ResponseWriter, r *http.Request) {
	if s.Scanner == nil {
		writeError(w, http.StatusForbidden, "cleanup is disabled")
		return
	}
	writeDoc(w, "cleanup", s.Scanner.Last())
}

// Logs is a tail of output.
type Logs struct {
	Source string `json:"source"`
	Text   string `json:"text"`
}

// logs returns the tail of a container's output (?container=ID) or of a
// process Forge started (?runnable=ID or ?pid=N). Processes started outside
// Forge have no readable output.
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("container") != "":
		if s.ContainerLogs == nil {
			writeError(w, http.StatusForbidden, "container logs are disabled")
			return
		}
		text, err := s.ContainerLogs(r.Context(), q.Get("container"), 300)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeDoc(w, "logs", Logs{Source: "docker logs", Text: text})
		return
	case q.Get("runnable") != "" || q.Get("pid") != "":
		if s.Runner == nil {
			writeError(w, http.StatusForbidden, "logs are disabled")
			return
		}
		var st runner.Started
		var ok bool
		if id := q.Get("runnable"); id != "" {
			st, ok = s.Runner.ForRunnable(id)
		} else {
			pid, err := strconv.Atoi(q.Get("pid"))
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid pid")
				return
			}
			st, ok = s.Runner.ForPID(pid)
		}
		if !ok {
			writeError(w, http.StatusNotFound, "no log: Forge can only show output of processes it started; macOS does not let it read other processes' output")
			return
		}
		writeDoc(w, "logs", Logs{Source: st.Log, Text: runner.Tail(st.Log, 64<<10)})
		return
	}
	writeError(w, http.StatusBadRequest, "give container, runnable, or pid")
}

// OpenRequest asks to open a discovered project in an app.
type OpenRequest struct {
	Target  launch.Target `json:"target"`
	Project string        `json:"project"`
}

func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	var req OpenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request: "+err.Error())
		return
	}
	res, err := s.Live.Current(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	// Only discovered project roots may be opened, never arbitrary paths.
	known := false
	for _, p := range res.Snap.Projects {
		known = known || p.Root == req.Project
	}
	if !known {
		writeError(w, http.StatusNotFound, "not a discovered project")
		return
	}
	preferred := map[launch.Target]string{launch.Editor: s.Live.CurrentConfig().Editor, launch.Terminal: s.Live.CurrentConfig().Terminal}[req.Target]
	app, err := openFunc(req.Target, req.Project, preferred)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeDoc(w, "open", map[string]string{"app": app})
}

// openFunc is launch.Open; replaced in tests so they never start apps.
var openFunc = launch.Open

// ParseSince accepts Go durations plus a day suffix: 90m, 24h, 7d.
func ParseSince(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid duration %q (examples: 90m, 24h, 7d)", s)
	}
	return d, nil
}

func intParam(r *http.Request, name string, def, lo, hi int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, lo, hi)
	}
	return n, nil
}

func writeDoc(w http.ResponseWriter, command string, doc any) {
	w.Header().Set("Content-Type", "application/json")
	if err := output.JSON(w, command, doc); err != nil {
		// Headers are sent; nothing more can be reported to the client.
		return
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
