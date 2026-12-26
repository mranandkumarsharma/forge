package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mranandkumarsharma/forge/internal/agent"
	"github.com/mranandkumarsharma/forge/internal/engine"
	"github.com/mranandkumarsharma/forge/internal/platform"
)

func init() {
	commands["agent"] = command{"Background notifications: forge agent install|uninstall|status|test", runAgent}
}

func runAgent(ctx context.Context, env *Env, args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(env.Stderr, "usage: forge agent install|uninstall|status|test|run")
		return ExitUsage
	}
	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge agent:", err)
		return ExitFailure
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(env.Stderr, "forge agent:", err)
		return ExitFailure
	}
	statePath := filepath.Join(paths.DataDir, "agent.json")
	logPath := filepath.Join(paths.DataDir, "agent.log")

	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err == nil {
			exe, err = filepath.EvalSymlinks(exe)
		}
		if err != nil {
			fmt.Fprintln(env.Stderr, "forge agent: locating the forge binary:", err)
			return ExitFailure
		}
		if agent.TemporaryPath(exe) {
			fmt.Fprintf(env.Stderr, "forge agent: %s is a temporary build; copy forge somewhere stable first (e.g. ~/bin/forge) and run install from there\n", exe)
			return ExitFailure
		}
		if err := os.MkdirAll(paths.DataDir, 0o700); err != nil {
			fmt.Fprintln(env.Stderr, "forge agent:", err)
			return ExitFailure
		}
		jobEnv := map[string]string{}
		if h := os.Getenv(platform.EnvHome); h != "" {
			jobEnv[platform.EnvHome] = h
		}
		plist, err := agent.Install(home, exe, logPath, jobEnv)
		if err != nil {
			fmt.Fprintln(env.Stderr, "forge agent:", err)
			return ExitFailure
		}
		fmt.Fprintf(env.Stdout, "Installed %s\nForge now checks every %s and notifies you of new problems.\n", platform.RedactHome(plist), agent.Interval)
		fmt.Fprintln(env.Stdout, "Notifications appear only for expectations, containers, disk, and memory problems. Undo with: forge agent uninstall")
		fmt.Fprintln(env.Stdout, "If no notifications appear, allow them for \"Script Editor\" in System Settings > Notifications (macOS shows them through it).")
		return ExitOK

	case "uninstall":
		removed, err := agent.Uninstall(home)
		if err != nil {
			fmt.Fprintln(env.Stderr, "forge agent:", err)
			return ExitFailure
		}
		if removed {
			fmt.Fprintln(env.Stdout, "Background agent removed.")
		} else {
			fmt.Fprintln(env.Stdout, "The background agent was not installed.")
		}
		return ExitOK

	case "status":
		_, statErr := os.Stat(agent.PlistPath(home))
		st, _ := agent.LoadState(statePath)
		fmt.Fprintf(env.Stdout, "Installed  %v\nRunning    %v\n", statErr == nil, agent.Loaded())
		if !st.LastRun.IsZero() {
			fmt.Fprintf(env.Stdout, "Last check %s (%s ago)\n", st.LastRun.Format(time.RFC1123), time.Since(st.LastRun).Round(time.Second))
		}
		fmt.Fprintf(env.Stdout, "Open problems notified: %d\n", len(st.Notified))
		if st.LastError != "" {
			fmt.Fprintf(env.Stdout, "Last error %s\n", st.LastError)
		}
		fmt.Fprintf(env.Stdout, "Log        %s\n", platform.RedactHome(logPath))
		return ExitOK

	case "test":
		if err := agent.Notify(ctx, agent.Notification{Title: "Forge", Message: "Notifications work. Forge will tell you when a problem appears."}); err != nil {
			fmt.Fprintln(env.Stderr, "forge agent: sending a notification:", err)
			return ExitFailure
		}
		fmt.Fprintln(env.Stdout, "Sent a test notification. If you did not see it, check System Settings > Notifications.")
		return ExitOK

	case "run":
		return agentRun(ctx, env, statePath)
	}
	fmt.Fprintf(env.Stderr, "forge agent: unknown subcommand %q\n", args[0])
	return ExitUsage
}

// agentRun is one background check, invoked by launchd every minute.
func agentRun(ctx context.Context, env *Env, statePath string) int {
	st, _ := agent.LoadState(statePath)
	defer func() {
		st.LastRun = time.Now()
		if err := agent.SaveState(statePath, st); err != nil {
			fmt.Fprintln(env.Stderr, "forge agent: saving state:", err)
		}
	}()
	s, ok := openSession(ctx, env, "agent")
	if !ok {
		st.LastError = "could not load config or database (see log)"
		return ExitFailure
	}
	defer s.close()

	a, err := engine.Analyze(ctx, s.cfg, s.store, "agent", engine.Options{CPU: true})
	if err != nil {
		st.LastError = err.Error()
		fmt.Fprintln(env.Stderr, "forge agent:", err)
		return ExitFailure
	}
	st.LastError = ""
	if time.Since(st.LastSave) >= agent.SaveEvery {
		if _, ok := s.save(ctx, env, "agent", a.Snap); ok {
			st.LastSave = time.Now()
		}
	}
	notes, now := agent.Diff(st.Notified, a.Snap.Runs, a.Snap.Findings)
	for _, err := range agent.Send(notes, now, func(n agent.Notification) error { return agent.Notify(ctx, n) }) {
		fmt.Fprintln(env.Stderr, "forge agent: notification failed:", err)
	}
	st.Notified = now
	return ExitOK
}
