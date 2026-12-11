package app

import (
	"context"
	"fmt"
	"os"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"

	"github.com/mranandkumarsharma/forge/internal/live"
	"github.com/mranandkumarsharma/forge/internal/tui"
)

func init() {
	commands["top"] = command{"Live terminal dashboard (read-only; q to quit)", runTop}
}

func runTop(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "top")
	interval := fs.Duration("interval", 2*time.Second, "refresh interval (minimum 1s)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if *interval < time.Second {
		fmt.Fprintln(env.Stderr, "forge top: -interval must be at least 1s")
		return ExitUsage
	}
	// Without a terminal (pipes, scripts), fall back to a one-shot inspect.
	out, isFile := env.Stdout.(*os.File)
	if !isFile || !term.IsTerminal(out.Fd()) {
		fmt.Fprintln(env.Stderr, "forge top: stdout is not a terminal; showing 'forge inspect' instead")
		return runInspect(ctx, env, nil)
	}

	s, ok := openSession(ctx, env, "top")
	if !ok {
		return ExitFailure
	}
	defer s.close()

	svc := live.New(s.cfg, s.store, "top")
	svc.MinInterval = *interval
	p := tea.NewProgram(tui.New(svc, *interval, version()), tea.WithContext(ctx), tea.WithOutput(out))
	if _, err := p.Run(); err != nil && ctx.Err() == nil {
		fmt.Fprintln(env.Stderr, "forge top:", err)
		return ExitFailure
	}
	return ExitOK
}
