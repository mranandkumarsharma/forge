package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/mranandkumarsharma/forge/internal/actions"
	"github.com/mranandkumarsharma/forge/internal/api"
	"github.com/mranandkumarsharma/forge/internal/cleanup"
	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/discover"
	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/runner"
	"github.com/mranandkumarsharma/forge/internal/webui"
)

func init() {
	commands["dashboard"] = command{"Serve the local web dashboard on 127.0.0.1 (Ctrl-C to stop)", runDashboard}
}

func runDashboard(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "dashboard")
	port := fs.Int("port", 0, "port on 127.0.0.1 (0 picks a free port)")
	noOpen := fs.Bool("no-open", false, "do not open a browser")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintln(env.Stderr, "forge dashboard: -port must be 0-65535")
		return ExitUsage
	}
	s, ok := openSession(ctx, env, "dashboard")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	token, err := api.NewToken()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard: generating token:", err)
		return ExitFailure
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard:", err)
		return ExitFailure
	}
	ctl := docker.NewControl()
	scanner := &cleanup.Scanner{Home: home, Docker: ctl}
	paths0, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard:", err)
		return ExitFailure
	}
	run := &runner.Runner{LogDir: filepath.Join(home, "Library", "Logs", "Forge"), Registry: filepath.Join(paths0.DataDir, "started.json")}
	planner := &actions.Planner{Engine: actions.NewEngine(s.store), OS: actions.SystemOS{}, Docker: ctl, Cleanup: scanner.Items, ExitWait: 3 * time.Second,
		Runnables: discover.Runnables, Starter: run}
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard:", err)
		return ExitFailure
	}
	srv := &api.Server{Live: live.New(s.cfg, s.store, "dashboard"), Store: s.store, Token: token, Version: version(),
		Planner: planner, ConfigPath: paths.ConfigFile, Scanner: scanner, Runner: run, ContainerLogs: ctl.ContainerLogs}
	ln, err := srv.Listen(*port)
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard:", err)
		return ExitFailure
	}
	// The token travels in the URL fragment, which browsers never send to
	// the server or put in Referer headers; the page reads it from there.
	url := fmt.Sprintf("http://127.0.0.1:%d/#token=%s", srv.Port(), token)
	fmt.Fprintf(env.Stdout, "Forge dashboard: %s\n", url)
	fmt.Fprintln(env.Stdout, "Listening on 127.0.0.1 only. Actions always ask for confirmation. Press Ctrl-C to stop.")
	if _, built := webui.FS(); !built {
		fmt.Fprintln(env.Stdout, "Note: this binary has no web frontend; the API is available. See README.")
	}
	if !*noOpen {
		if err := exec.Command("/usr/bin/open", url).Run(); err != nil {
			fmt.Fprintln(env.Stderr, "forge dashboard: could not open a browser:", err)
		}
	}
	if err := srv.Serve(ctx, ln); err != nil {
		fmt.Fprintln(env.Stderr, "forge dashboard:", err)
		return ExitFailure
	}
	return ExitOK
}
