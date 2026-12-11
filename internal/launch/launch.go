// Package launch opens a project in the user's editor, Finder, or Terminal.
// It changes nothing on disk; it only starts macOS apps via /usr/bin/open.
package launch

import (
	"fmt"
	"os"
	"os/exec"
)

// Target is where to open a project.
type Target string

const (
	Editor   Target = "editor"
	Finder   Target = "finder"
	Terminal Target = "terminal"
)

// editors are tried in order when no editor is configured.
var editors = []string{"Cursor", "Visual Studio Code", "Zed", "Sublime Text", "GoLand", "WebStorm", "Xcode"}

// terminals are tried in order; Terminal always exists on macOS.
var terminals = []string{"iTerm", "Ghostty", "Warp", "WezTerm", "Terminal"}

func installed(app string) bool {
	for _, dir := range []string{"/Applications", os.ExpandEnv("$HOME/Applications"), "/System/Applications/Utilities"} {
		if _, err := os.Stat(dir + "/" + app + ".app"); err == nil {
			return true
		}
	}
	return false
}

// App returns the app used for a target ("" for Finder), honoring a
// configured preference when that app is installed.
func App(t Target, preferred string) (string, error) {
	var candidates []string
	switch t {
	case Finder:
		return "", nil
	case Editor:
		candidates = editors
	case Terminal:
		candidates = terminals
	default:
		return "", fmt.Errorf("unknown target %q", t)
	}
	if preferred != "" && installed(preferred) {
		return preferred, nil
	}
	for _, a := range candidates {
		if installed(a) {
			return a, nil
		}
	}
	return "", fmt.Errorf("no %s app found; set it in the config file", t)
}

// Open opens dir with the target app. dir must be validated by the caller
// (the API only accepts discovered project roots).
func Open(t Target, dir, preferred string) (string, error) {
	app, err := App(t, preferred)
	if err != nil {
		return "", err
	}
	args := []string{dir}
	if app != "" {
		args = []string{"-a", app, dir}
	}
	if err := exec.Command("/usr/bin/open", args...).Run(); err != nil {
		return "", fmt.Errorf("opening %s: %w", dir, err)
	}
	if app == "" {
		app = "Finder"
	}
	return app, nil
}
