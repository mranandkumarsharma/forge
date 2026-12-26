// Package agent implements the optional background checker: a per-user
// launchd job that runs `forge agent run` every minute and sends a macOS
// notification when a problem appears or is resolved.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/domain"
	"github.com/mranandkumarsharma/forge/internal/rules"
)

// Label is the launchd job label.
const Label = "dev.forge.agent"

// Interval is how often launchd runs the check.
const Interval = 60 * time.Second

// SaveEvery limits how often the agent saves a snapshot.
const SaveEvery = 5 * time.Minute

// State is what the agent remembers between runs.
type State struct {
	LastRun   time.Time         `json:"last_run"`
	LastSave  time.Time         `json:"last_save"`
	Notified  map[string]string `json:"notified"` // finding ID -> title, for warnings and errors
	LastError string            `json:"last_error,omitempty"`
}

// LoadState reads the state file; a missing file is an empty state.
func LoadState(path string) (State, error) {
	st := State{Notified: map[string]string{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return State{Notified: map[string]string{}}, nil // corrupt state: start fresh
	}
	if st.Notified == nil {
		st.Notified = map[string]string{}
	}
	return st, nil
}

// SaveState writes the state file atomically with mode 0600.
func SaveState(path string, st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	// The menu bar's "Check now" can run beside the scheduled check, so each
	// needs its own temporary file.
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// Notification is one message to show.
type Notification struct {
	ID      string // of the finding
	Title   string
	Message string
}

// needs names the collectors each rule draws on. If one failed, the rule
// finds nothing, which says nothing about the problem.
var needs = map[string][]string{
	rules.RuleNotListening:     {"ports"},
	rules.RuleUnexpectedOwner:  {"ports", "processes", "projects", "docker"},
	rules.RuleOwnerUnknown:     {"ports"},
	rules.RuleHTTPUnhealthy:    {"ports", "http"},
	rules.RuleContainerHealth:  {"docker"},
	rules.RuleContainerRestart: {"docker"},
	rules.RuleContainerExited:  {"docker"},
	rules.RuleDiskLow:          {"filesystems"},
	rules.RuleMemoryPressure:   {"host"},
}

// Diff compares current findings with what was already notified. It returns
// notifications for new warnings/errors and for resolved ones, and the new
// notified set. Notes (info) never notify. runs tells which checks failed.
func Diff(prev map[string]string, runs []domain.CollectorRun, findings []domain.Finding) ([]Notification, map[string]string) {
	failed := map[string]domain.WarningKind{}
	for _, r := range runs {
		if r.Status == domain.RunFailed {
			failed[r.Collector] = r.FailKind
		}
	}
	now := map[string]string{}
	var out []Notification
	for _, f := range findings {
		if f.Severity.Rank() < domain.SeverityWarning.Rank() {
			continue
		}
		now[f.ID] = f.Title
		if _, seen := prev[f.ID]; !seen {
			title := "Forge: warning"
			if f.Severity == domain.SeverityError {
				title = "Forge: error"
			}
			out = append(out, Notification{ID: f.ID, Title: title, Message: f.Title})
		}
	}
	var resolved []Notification
	for id, t := range prev {
		if _, still := now[id]; still {
			continue
		}
		rule, _, _ := strings.Cut(id, ":")
		if rule == rules.RuleDirGrowth {
			continue // an event, not a state that ends
		}
		unseen, dockerClosed := false, false
		for _, c := range needs[rule] {
			kind, bad := failed[c]
			if c == "docker" && kind == domain.WarnUnavailable {
				dockerClosed = true // observed: there is no engine
				continue
			}
			unseen = unseen || bad
		}
		switch {
		case unseen:
			now[id] = t // decide when the check works again
		case dockerClosed && strings.HasPrefix(rule, "container."):
			// Its container is gone with the engine, not repaired.
		default:
			resolved = append(resolved, Notification{ID: id, Title: "Forge: resolved", Message: t})
		}
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Message < resolved[j].Message })
	return append(out, resolved...), now
}

// Send delivers notes. One that fails is taken back out of now (or, for a
// resolved problem, put back), so the next check sends it again.
func Send(notes []Notification, now map[string]string, send func(Notification) error) []error {
	var errs []error
	for _, n := range notes {
		if err := send(n); err != nil {
			errs = append(errs, err)
			if _, open := now[n.ID]; open {
				delete(now, n.ID)
			} else {
				now[n.ID] = n.Message
			}
		}
	}
	return errs
}

// notifyArgs builds the osascript command. Text is passed as arguments, not
// spliced into the script, so names in findings cannot inject AppleScript.
func notifyArgs(n Notification) []string {
	return []string{
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		n.Title, n.Message,
	}
}

// Notify shows a macOS notification.
func Notify(ctx context.Context, n Notification) error {
	return exec.CommandContext(ctx, "/usr/bin/osascript", notifyArgs(n)...).Run()
}

// plist is the launchd job definition.
type plist struct {
	XMLName xml.Name `xml:"plist"`
	Version string   `xml:"version,attr"`
	Dict    dict     `xml:"dict"`
}

type dict struct {
	Items []any
}

// MarshalXML writes key/value pairs in launchd's plist dialect.
func (d dict) MarshalXML(e *xml.Encoder, start xml.StartElement) error {
	if err := e.EncodeToken(start); err != nil {
		return err
	}
	for i := 0; i+1 < len(d.Items); i += 2 {
		if err := e.EncodeElement(d.Items[i], xml.StartElement{Name: xml.Name{Local: "key"}}); err != nil {
			return err
		}
		switch v := d.Items[i+1].(type) {
		case string:
			e.EncodeElement(v, xml.StartElement{Name: xml.Name{Local: "string"}})
		case int:
			e.EncodeElement(strconv.Itoa(v), xml.StartElement{Name: xml.Name{Local: "integer"}})
		case bool:
			name := "false"
			if v {
				name = "true"
			}
			e.EncodeToken(xml.StartElement{Name: xml.Name{Local: name}})
			e.EncodeToken(xml.EndElement{Name: xml.Name{Local: name}})
		case []string:
			arr := xml.StartElement{Name: xml.Name{Local: "array"}}
			e.EncodeToken(arr)
			for _, s := range v {
				e.EncodeElement(s, xml.StartElement{Name: xml.Name{Local: "string"}})
			}
			e.EncodeToken(arr.End())
		case map[string]string:
			inner := dict{}
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				inner.Items = append(inner.Items, k, v[k])
			}
			if err := e.EncodeElement(inner, xml.StartElement{Name: xml.Name{Local: "dict"}}); err != nil {
				return err
			}
		}
	}
	return e.EncodeToken(start.End())
}

// Plist renders the launchd job for the forge binary at exe.
func Plist(exe, logPath string, env map[string]string) ([]byte, error) {
	items := []any{
		"Label", Label,
		"ProgramArguments", []string{exe, "agent", "run"},
		"StartInterval", int(Interval.Seconds()),
		"RunAtLoad", true,
		"ProcessType", "Background",
		"LowPriorityIO", true,
		"Nice", 10,
		"StandardOutPath", logPath,
		"StandardErrorPath", logPath,
	}
	if len(env) > 0 {
		items = append(items, "EnvironmentVariables", env)
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	buf.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(plist{Version: "1.0", Dict: dict{Items: items}}); err != nil {
		return nil, err
	}
	buf.WriteString("\n")
	// launchd rejects <true></true> (bootstrap fails with "Input/output
	// error") although plutil accepts it; it requires the self-closing form.
	out := bytes.ReplaceAll(buf.Bytes(), []byte("<true></true>"), []byte("<true/>"))
	out = bytes.ReplaceAll(out, []byte("<false></false>"), []byte("<false/>"))
	return out, nil
}

// PlistPath is where the job is installed.
func PlistPath(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", Label+".plist")
}

// launchctl runs launchctl for the current user's GUI domain. Tests replace it.
var launchctl = func(args ...string) ([]byte, error) {
	return exec.Command("/bin/launchctl", args...).CombinedOutput()
}

func domainTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// Install writes the plist and loads the job, replacing an existing one.
func Install(home, exe, logPath string, env map[string]string) (string, error) {
	b, err := Plist(exe, logPath, env)
	if err != nil {
		return "", err
	}
	path := PlistPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	launchctl("bootout", domainTarget()+"/"+Label) // ignore: may not be loaded
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", err
	}
	// bootout returns before launchd has let go of the old job; until then
	// bootstrap fails.
	var out []byte
	for range 10 {
		if out, err = launchctl("bootstrap", domainTarget(), path); err == nil {
			return path, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	os.Remove(path) // a failed install leaves nothing behind
	return "", fmt.Errorf("launchctl bootstrap: %v: %s", err, bytes.TrimSpace(out))
}

// TemporaryPath reports whether exe lives somewhere that is cleaned up
// (temp directories, go build caches), where a launchd job would break.
func TemporaryPath(exe string) bool {
	forms := func(p string) []string {
		out := []string{filepath.Clean(p)}
		if r, err := filepath.EvalSymlinks(p); err == nil && r != out[0] {
			out = append(out, r)
		}
		return out
	}
	exes := forms(exe)
	for _, e := range exes {
		if strings.Contains(e, "/go-build") {
			return true
		}
	}
	for _, dir := range []string{os.TempDir(), "/tmp", "/private/tmp", "/var/folders", "/private/var/folders"} {
		for _, d := range forms(dir) {
			for _, e := range exes {
				if e == d || strings.HasPrefix(e, strings.TrimSuffix(d, "/")+"/") {
					return true
				}
			}
		}
	}
	return false
}

// Uninstall unloads the job and removes the plist.
func Uninstall(home string) (bool, error) {
	path := PlistPath(home)
	launchctl("bootout", domainTarget()+"/"+Label)
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Loaded reports whether launchd has the job.
func Loaded() bool {
	_, err := launchctl("print", domainTarget()+"/"+Label)
	return err == nil
}
