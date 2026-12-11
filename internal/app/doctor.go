package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/mranandkumarsharma/forge/internal/collectors/docker"
	"github.com/mranandkumarsharma/forge/internal/collectors/network"
	"github.com/mranandkumarsharma/forge/internal/config"
	"github.com/mranandkumarsharma/forge/internal/output"
	"github.com/mranandkumarsharma/forge/internal/platform"
	"github.com/mranandkumarsharma/forge/internal/store"
)

// CheckStatus is the outcome of one doctor check.
type CheckStatus string

const (
	CheckOK   CheckStatus = "ok"
	CheckWarn CheckStatus = "warn"
	CheckFail CheckStatus = "fail"
	CheckInfo CheckStatus = "info"
)

// Check is one line of `forge doctor` output.
type Check struct {
	Name    string      `json:"name"`
	Status  CheckStatus `json:"status"`
	Summary string      `json:"summary"`
	Details []string    `json:"details,omitempty"`
}

// DoctorReport is the JSON shape of `forge doctor --json`.
type DoctorReport struct {
	Version string  `json:"version"`
	Checks  []Check `json:"checks"`
	Healthy bool    `json:"healthy"` // false if any check failed
}

func runDoctor(ctx context.Context, env *Env, args []string) int {
	fs := newFlags(env, "doctor")
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}

	rep := doctor(ctx)
	if *asJSON {
		if err := output.JSON(env.Stdout, "doctor", rep); err != nil {
			fmt.Fprintln(env.Stderr, "forge doctor:", err)
			return ExitFailure
		}
	} else {
		printDoctor(env.Stdout, rep)
	}
	if !rep.Healthy {
		return ExitFailure
	}
	return ExitOK
}

func doctor(ctx context.Context) DoctorReport {
	rep := DoctorReport{Version: version()}
	rep.Checks = append(rep.Checks, checkPlatform())

	paths, err := platform.ResolvePaths()
	if err != nil {
		rep.Checks = append(rep.Checks, Check{Name: "paths", Status: CheckFail, Summary: err.Error()})
		return finish(rep)
	}
	rep.Checks = append(rep.Checks, checkConfig(paths.ConfigFile), checkDatabase(ctx, paths.Database))
	rep.Checks = append(rep.Checks, checkSockets(), dockerCheck(ctx), Check{
		Name: "collectors", Status: CheckInfo,
		Summary: "host, processes, ports, filesystems, directories, docker, projects",
	})
	return finish(rep)
}

func finish(rep DoctorReport) DoctorReport {
	rep.Healthy = true
	for _, c := range rep.Checks {
		if c.Status == CheckFail {
			rep.Healthy = false
		}
	}
	return rep
}

func checkPlatform() Check {
	c := Check{Name: "platform"}
	ver, err := platform.OSVersion()
	if err != nil {
		c.Status, c.Summary = CheckFail, fmt.Sprintf("%s/%s is not supported: %v", runtime.GOOS, runtime.GOARCH, err)
		return c
	}
	c.Status = CheckOK
	c.Summary = fmt.Sprintf("macOS %s (%s)", ver, runtime.GOARCH)
	if os.Geteuid() == 0 {
		c.Status = CheckWarn
		c.Details = append(c.Details, "running as root: Forge does not need root, and results will differ from normal use")
	} else {
		c.Details = append(c.Details, "running unprivileged: other users' working directories and socket owners are not visible")
	}
	return c
}

func checkConfig(path string) Check {
	c := Check{Name: "config"}
	created := false
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		if err := config.WriteDefault(path); err != nil {
			c.Status, c.Summary = CheckFail, "could not create default config: "+err.Error()
			return c
		}
		created = true
	}
	l, err := config.Load(path)
	if err != nil {
		c.Status, c.Summary = CheckFail, err.Error()
		return c
	}
	c.Status = CheckOK
	c.Summary = platform.RedactHome(path)
	if created {
		c.Summary += " (created with defaults)"
	}
	for _, w := range l.Warnings {
		c.Status = CheckWarn
		c.Details = append(c.Details, w.Message)
	}
	for _, r := range l.Config.Projects.Roots {
		state := "found"
		if _, err := os.Stat(r); err != nil {
			state = "missing, skipped"
		}
		c.Details = append(c.Details, fmt.Sprintf("project root %s (%s)", platform.RedactHome(r), state))
	}
	c.Details = append(c.Details, fmt.Sprintf("%d expectation(s), %d monitored dir(s)", len(l.Config.Expectations), len(l.Config.MonitoredDirs)))
	return c
}

func checkDatabase(ctx context.Context, path string) Check {
	c := Check{Name: "database"}
	s, err := store.Open(ctx, path)
	if err != nil {
		c.Status, c.Summary = CheckFail, err.Error()
		return c
	}
	defer s.Close()
	h, err := s.Check(ctx)
	if err != nil {
		c.Status, c.Summary = CheckFail, err.Error()
		return c
	}
	c.Summary = platform.RedactHome(h.Path)
	c.Details = []string{
		fmt.Sprintf("schema version %d", h.SchemaVersion),
		fmt.Sprintf("size %s", humanBytes(h.SizeBytes)),
		"integrity " + h.Integrity,
	}
	c.Status = CheckOK
	if h.Integrity != "ok" {
		c.Status = CheckFail
	}
	return c
}

func checkSockets() Check {
	c := Check{Name: "sockets"}
	err := network.Probe()
	switch {
	case err == nil:
		c.Status, c.Summary = CheckOK, "kernel socket table readable: port owners visible for all users"
	case errors.Is(err, network.ErrRestricted):
		c.Status, c.Summary = CheckWarn, "only Forge's own sockets visible; ports falls back to lsof (your processes only)"
		c.Details = []string{"Forge was launched by an unsigned program (e.g. go run). Run the forge binary directly from a terminal."}
	default:
		c.Status, c.Summary = CheckWarn, "kernel socket table unusable; ports falls back to lsof (your processes only)"
		c.Details = []string{err.Error()}
	}
	return c
}

func printDoctor(w io.Writer, rep DoctorReport) {
	fmt.Fprintf(w, "forge %s\n\n", rep.Version)
	for _, c := range rep.Checks {
		fmt.Fprintf(w, "[%-4s] %-10s %s\n", c.Status, c.Name, c.Summary)
		for _, d := range c.Details {
			fmt.Fprintf(w, "       %-10s - %s\n", "", d)
		}
	}
	if rep.Healthy {
		fmt.Fprintln(w, "\nNo failures.")
	} else {
		fmt.Fprintln(w, "\nOne or more checks failed.")
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// dockerCheck is the doctor line for Docker. An absent engine is a warning:
// Forge works without Docker.
func dockerCheck(ctx context.Context) Check {
	c := Check{Name: "docker"}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	e, err := docker.Probe(ctx)
	if err != nil {
		c.Status, c.Summary = CheckWarn, "not available; Docker features disabled"
		where := e.Context
		if e.Endpoint != "" {
			where += " (" + platform.RedactHome(strings.TrimPrefix(e.Endpoint, "unix://")) + ")"
		}
		if where != "" {
			c.Details = append(c.Details, "active context "+where)
		}
		c.Details = append(c.Details, err.Error())
		return c
	}
	c.Status = CheckOK
	c.Summary = fmt.Sprintf("%s %s, context %s", e.Kind, e.Version, e.Context)
	if e.Kind == "docker-desktop" {
		c.Details = append(c.Details, "Docker Desktop support is untested: please report problems")
	}
	return c
}
