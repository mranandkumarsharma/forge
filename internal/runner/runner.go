// Package runner starts project commands found by internal/discover,
// detached, with output in a log file, and remembers what it started so the
// dashboards can show those logs.
package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/output"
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
	// StartMS is the process's kernel start time. PIDs are reused; a record
	// without it cannot be trusted to identify a running process.
	StartMS int64 `json:"start_ms,omitempty"`
}

// Runner starts commands and records them in a registry file.
type Runner struct {
	LogDir   string // e.g. ~/Library/Logs/Forge
	Registry string // JSON file of started processes
	// Settle is how long a started process must survive to count as started.
	Settle time.Duration
	// ProcessStart returns a running process's start time in milliseconds.
	ProcessStart func(pid int) (int64, error)

	mu sync.Mutex
}

// extraPath are common tool locations added to PATH, because a dashboard or
// agent may run with a minimal environment.
var extraPath = []string{"/opt/homebrew/bin", "/usr/local/bin", "$HOME/.bun/bin", "$HOME/.volta/bin", "$HOME/.local/bin", "$HOME/go/bin"}

// Environ is the environment started commands get: Forge's own, with common
// tool locations added to PATH.
func Environ() []string { return environ(filepath.SplitList(os.Getenv("PATH"))) }

// ToolEnviron is Environ without PATH entries that depend on the current
// folder, such as "." or "node_modules/.bin". It is for commands Forge runs
// itself: in a project's folder those entries would find the project's files.
func ToolEnviron() []string {
	var dirs []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	return environ(dirs)
}

func environ(dirs []string) []string {
	for _, d := range extraPath {
		if d = os.ExpandEnv(d); !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	path := strings.Join(dirs, ":")
	out := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+path)
}

// LookPath finds a command using the augmented PATH. Like a shell started
// elsewhere, it never finds a file through the current folder.
func LookPath(name string) (string, error) {
	if strings.Contains(name, "/") {
		if _, err := os.Stat(name); err != nil {
			return "", err
		}
		return name, nil
	}
	for _, kv := range ToolEnviron() {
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

// Succeeds runs a quick, read-only tool command and reports whether it
// exited successfully. Never use it for project commands.
func Succeeds(ctx context.Context, argv ...string) bool {
	bin, err := LookPath(argv[0])
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	cmd.Env = ToolEnviron()
	return cmd.Run() == nil
}

// LogPath is where a runnable's output goes. The number tells projects
// apart whose folders have the same name.
func (r *Runner) LogPath(rn discover.Runnable) string {
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(filepath.Base(rn.Project)+"-"+rn.Name, "_")
	sum := sha256.Sum256([]byte(rn.Project))
	return filepath.Join(r.LogDir, safe+"-"+hex.EncodeToString(sum[:4])+".log")
}

// maxLog is the size at which a log is set aside when its command starts
// again. One earlier file is kept.
const maxLog = 10 << 20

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
	if info, err := os.Stat(logPath); err == nil && info.Size() > maxLog {
		if err := os.Rename(logPath, logPath+".old"); err != nil {
			return Started{}, err
		}
	}
	logf, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return Started{}, err
	}
	defer logf.Close()
	fmt.Fprintf(logf, "\n"+startMark+" %q in %s at %s =====\n", rn.Display, rn.Project, time.Now().Format(time.RFC3339))

	if rn.Kind != discover.KindProcess {
		if err := runToEnd(ctx, rn, bin, logf); err != nil {
			return Started{}, fmt.Errorf("%s failed: %v. Last output:\n%s", rn.Display, err, LastOutput(logPath))
		}
		return Started{Project: rn.Project, RunnableID: rn.ID, Name: rn.Name, Display: rn.Display, Log: logPath, StartedAt: time.Now()}, nil
	}

	cmd := exec.Command(bin, rn.Argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = workDir(rn), Environ(), logf, logf
	cmd.Stdin = nil
	// New session: the process outlives Forge and is not tied to a terminal.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return Started{}, err
	}
	var startMS int64
	if r.ProcessStart != nil {
		startMS, _ = r.ProcessStart(cmd.Process.Pid) // 0: unknown, and treated so
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }() // reap it whenever it exits

	settle := rn.Settle
	if settle == 0 {
		settle = r.Settle
	}
	if settle == 0 {
		settle = 2 * time.Second
	}
	select {
	case err := <-exited:
		return Started{}, fmt.Errorf("%s exited right away (%v). Last output:\n%s", rn.Display, err, LastOutput(logPath))
	case <-time.After(settle):
	}
	st := Started{PID: cmd.Process.Pid, Project: rn.Project, RunnableID: rn.ID, Name: rn.Name, Display: rn.Display, Log: logPath, StartedAt: time.Now(), StartMS: startMS}
	return st, r.record(st)
}

func workDir(rn discover.Runnable) string {
	if rn.Dir != "" {
		return rn.Dir
	}
	return rn.Project
}

// runToEnd runs a command that is expected to finish, such as a migration
// or `docker compose up -d`. Cancelling ctx stops its whole process group.
func runToEnd(ctx context.Context, rn discover.Runnable, bin string, log *os.File) error {
	timeout := rn.Timeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, rn.Argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = workDir(rn), Environ(), log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("still running after %v, so it was stopped", timeout)
	}
	return err
}

func (r *Runner) record(st Started) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// forge up, forge top, and the dashboard share this file.
	lock, err := os.OpenFile(r.Registry+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close() // closing releases the lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	all, err := r.load()
	if err != nil {
		return err // writing now would lose what is recorded there
	}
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

// ForPID returns the most recent start record for pid, if Forge started it
// and the number has not been given to another process since.
func (r *Runner) ForPID(pid int) (Started, bool) {
	var start int64 // of the process that has the number now; 0 if none
	if r.ProcessStart != nil {
		start, _ = r.ProcessStart(pid)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, _ := r.load()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].PID == pid {
			return all[i], start == 0 || start == all[i].StartMS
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

// startMark begins the line written to a log before each start.
const startMark = "===== forge started "

// LastOutput returns the end of the output of the most recent start in a
// log file, without the header line.
func LastOutput(path string) string {
	text := Tail(path, 2000)
	if i := strings.LastIndex(text, startMark); i >= 0 {
		_, text, _ = strings.Cut(text[i:], "\n")
	}
	if text = strings.TrimSpace(text); text == "" {
		return "(none)"
	}
	return text
}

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
	return output.Plain(string(b))
}
