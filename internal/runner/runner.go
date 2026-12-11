// Package runner starts project commands found by internal/discover,
// detached, with output in a log file, and remembers what it started so the
// dashboards can show those logs.
package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/discover"
)

// Started is a process Forge launched.
type Started struct {
	PID        int       `json:"pid"`
	Project    string    `json:"project"`
	RunnableID string    `json:"runnable_id"`
	Name       string    `json:"name"`
	Display    string    `json:"display"`
	Log        string    `json:"log"`
	StartedAt  time.Time `json:"started_at"`
}

// Runner starts commands and records them in a registry file.
type Runner struct {
	LogDir   string // e.g. ~/Library/Logs/Forge
	Registry string // JSON file of started processes
	// Settle is how long a started process must survive to count as started.
	Settle time.Duration

	mu sync.Mutex
}

// extraPath are common tool locations added to PATH, because a dashboard or
// agent may run with a minimal environment.
var extraPath = []string{"/opt/homebrew/bin", "/usr/local/bin", "$HOME/.bun/bin", "$HOME/.volta/bin", "$HOME/.local/bin", "$HOME/go/bin"}

func env() []string {
	path := os.Getenv("PATH")
	for _, d := range extraPath {
		d = os.ExpandEnv(d)
		if !strings.Contains(":"+path+":", ":"+d+":") {
			path += ":" + d
		}
	}
	out := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+path)
}

// LookPath finds a command using the augmented PATH.
func LookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		if _, err := os.Stat(name); err != nil {
			return "", err
		}
		return name, nil
	}
	for _, kv := range env() {
		if p, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(p) {
				full := filepath.Join(dir, name)
				if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
					return full, nil
				}
			}
		}
	}
	return "", fmt.Errorf("%s not found in PATH", name)
}

// LogPath is where a runnable's output goes.
func (r *Runner) LogPath(rn discover.Runnable) string {
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(rn.Project)+"-"+rn.Name, "_")
	return filepath.Join(r.LogDir, safe+".log")
}

// Start runs rn. Process runnables are detached (own session) and must stay
// up for Settle; compose runnables run to completion (`up -d` returns).
func (r *Runner) Start(ctx context.Context, rn discover.Runnable) (Started, error) {
	if len(rn.Argv) == 0 {
		return Started{}, errors.New("empty command")
	}
	bin, err := LookPath(rn.Argv[0])
	if err != nil {
		return Started{}, err
	}
	if err := os.MkdirAll(r.LogDir, 0o700); err != nil {
		return Started{}, err
	}
	logPath := r.LogPath(rn)
	logf, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return Started{}, err
	}
	defer logf.Close()
	fmt.Fprintf(logf, "\n===== forge started %q in %s at %s =====\n", rn.Display, rn.Project, time.Now().Format(time.RFC3339))

	if rn.Kind == "compose" {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(cctx, bin, rn.Argv[1:]...)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = rn.Project, env(), logf, logf
		if err := cmd.Run(); err != nil {
			return Started{}, fmt.Errorf("%s failed: %v\n%s", rn.Display, err, Tail(logPath, 2000))
		}
		return Started{Project: rn.Project, RunnableID: rn.ID, Name: rn.Name, Display: rn.Display, Log: logPath, StartedAt: time.Now()}, nil
	}

	cmd := exec.Command(bin, rn.Argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = rn.Project, env(), logf, logf
	cmd.Stdin = nil
	// New session: the process outlives Forge and is not tied to a terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return Started{}, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }() // reap it whenever it exits

	settle := r.Settle
	if settle == 0 {
		settle = 2 * time.Second
	}
	select {
	case err := <-exited:
		return Started{}, fmt.Errorf("%s exited right away (%v). Last output:\n%s", rn.Display, err, Tail(logPath, 2000))
	case <-time.After(settle):
	}
	st := Started{PID: cmd.Process.Pid, Project: rn.Project, RunnableID: rn.ID, Name: rn.Name, Display: rn.Display, Log: logPath, StartedAt: time.Now()}
	return st, r.record(st)
}

func (r *Runner) record(st Started) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, _ := r.load()
	all = append(all, st)
	if len(all) > 200 {
		all = all[len(all)-200:]
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.Registry + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.Registry)
}

func (r *Runner) load() ([]Started, error) {
	b, err := os.ReadFile(r.Registry)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []Started
	if json.Unmarshal(b, &all) != nil {
		return nil, nil
	}
	return all, nil
}

// ForPID returns the most recent start record for pid, if Forge started it.
func (r *Runner) ForPID(pid int) (Started, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, _ := r.load()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].PID == pid {
			return all[i], true
		}
	}
	return Started{}, false
}

// ForRunnable returns the most recent start of a runnable.
func (r *Runner) ForRunnable(id string) (Started, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, _ := r.load()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].RunnableID == id {
			return all[i], true
		}
	}
	return Started{}, false
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07]*\x07`)

// Tail returns the last maxBytes of a log file as plain text (color codes
// removed, starting at a line boundary).
func Tail(path string, maxBytes int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	off := max(info.Size()-maxBytes, 0)
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, maxBytes))
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return ansi.ReplaceAllString(string(b), "")
}
