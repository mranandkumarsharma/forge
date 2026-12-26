// Package app wires CLI commands to Forge's core packages.
package app

import (
	"context"
	"flag"
	"fmt"
	"io"
	"runtime/debug"
	"sort"

	"github.com/mranandkumarsharma/forge/internal/output"
)

// Exit codes. Stable: scripts may depend on them.
const (
	ExitOK      = 0
	ExitFailure = 1 // the command ran and found a failure, or hit an error
	ExitUsage   = 2 // invalid invocation
	// ExitFindings means `forge health` ran and found warnings or errors.
	ExitFindings = 3
)

// Version is set at build time with -ldflags "-X .../internal/app.Version=v0.1.0".
var Version = ""

type command struct {
	summary string
	run     func(ctx context.Context, env *Env, args []string) int
}

// Env carries a command's output streams.
type Env struct {
	Stdout io.Writer // text; control characters in names are shown as "?"
	Stderr io.Writer // the same
	Raw    io.Writer // stdout itself, for JSON and the terminal dashboard
}

var commands = map[string]command{
	"version": {"Print the Forge version", runVersion},
	"doctor":  {"Check configuration, database, and platform capabilities", runDoctor},
}

// Run executes the CLI with args (excluding the program name) and returns an exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	env := &Env{Stdout: output.Terminal(stdout), Stderr: output.Terminal(stderr), Raw: stdout}
	stdout, stderr = env.Stdout, env.Stderr
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage(stdout)
		if len(args) == 0 {
			return ExitUsage
		}
		return ExitOK
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "forge: unknown command %q\n\n", args[0])
		usage(stderr)
		return ExitUsage
	}
	return cmd.run(ctx, env, args[1:])
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Forge: local developer environment observability.")
	fmt.Fprintln(w, "\nUsage: forge <command> [flags]\n\nCommands:")
	names := make([]string, 0, len(commands))
	for n := range commands {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintf(w, "  %-10s %s\n", n, commands[n].summary)
	}
	fmt.Fprintln(w, "\nRun 'forge <command> -h' for command flags.")
}

// newFlags creates a flag set that reports errors instead of exiting.
func newFlags(env *Env, name string) *flag.FlagSet {
	fs := flag.NewFlagSet("forge "+name, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	return fs
}

// parse handles -h and flag errors uniformly. ok=false means return code.
func parse(fs *flag.FlagSet, args []string) (code int, ok bool) {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return ExitOK, false
		}
		return ExitUsage, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(fs.Output(), "%s: unexpected argument %q\n", fs.Name(), fs.Arg(0))
		return ExitUsage, false
	}
	return 0, true
}

func version() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func runVersion(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "version")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	fmt.Fprintf(env.Stdout, "forge %s\n", version())
	return ExitOK
}
