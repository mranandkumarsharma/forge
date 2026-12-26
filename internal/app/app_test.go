package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mranandkumarsharma/forge/internal/platform"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestUsageAndUnknown(t *testing.T) {
	if code, _, _ := run(t); code != ExitUsage {
		t.Errorf("no args: exit %d", code)
	}
	if code, out, _ := run(t, "--help"); code != ExitOK || !strings.Contains(out, "doctor") {
		t.Errorf("--help: exit %d out %q", code, out)
	}
	if code, _, errs := run(t, "frobnicate"); code != ExitUsage || !strings.Contains(errs, "unknown command") {
		t.Errorf("unknown: exit %d err %q", code, errs)
	}
	if code, _, _ := run(t, "doctor", "--bogus"); code != ExitUsage {
		t.Errorf("bad flag: exit %d", code)
	}
	if code, _, _ := run(t, "version", "extra"); code != ExitUsage {
		t.Errorf("extra arg: exit %d", code)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != ExitOK || !strings.HasPrefix(out, "forge ") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestDoctorJSON(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("doctor reports unsupported platform off macOS")
	}
	home := t.TempDir()
	t.Setenv(platform.EnvHome, home)

	code, out, errs := run(t, "doctor", "--json")
	if code != ExitOK {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errs)
	}
	var env struct {
		SchemaVersion int          `json:"schema_version"`
		Command       string       `json:"command"`
		Data          DoctorReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if env.SchemaVersion != 1 || env.Command != "doctor" || !env.Data.Healthy {
		t.Fatalf("envelope = %+v", env)
	}
	got := map[string]CheckStatus{}
	for _, c := range env.Data.Checks {
		got[c.Name] = c.Status
	}
	if got["config"] != CheckOK || got["database"] != CheckOK {
		t.Errorf("checks = %v", got)
	}
	// Forge wrote only inside FORGE_HOME, with private permissions.
	for _, p := range []string{"config.yaml", "data/forge.db"} {
		info, err := os.Stat(filepath.Join(home, p))
		if err != nil {
			t.Fatalf("%s not created: %v", p, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %o", p, info.Mode().Perm())
		}
	}
	// Second run: config exists, not recreated.
	if code, out, _ := run(t, "doctor"); code != ExitOK || strings.Contains(out, "created with defaults") {
		t.Errorf("second run: exit %d\n%s", code, out)
	}
}

func TestDoctorFailsOnBadConfig(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	home := t.TempDir()
	t.Setenv(platform.EnvHome, home)
	os.WriteFile(filepath.Join(home, "config.yaml"), []byte("expectations:\n  - port: 99999\n"), 0o600)
	code, out, _ := run(t, "doctor")
	if code != ExitFailure || !strings.Contains(out, "[fail] config") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// Names of processes, folders, and containers are chosen by others. In a
// terminal their control characters would act instead of being shown.
func TestTextOutputHasNoControlCharacters(t *testing.T) {
	evil := "x\x1b[2J\u202ey"
	commands["test-evil"] = command{"", func(_ context.Context, env *Env, args []string) int {
		if len(args) > 0 {
			emitJSON(env, "test-evil", evil)
			return ExitOK
		}
		fmt.Fprintf(env.Stdout, "a\t%s\n", evil)
		fmt.Fprintln(env.Stderr, evil)
		return ExitOK
	}}
	defer delete(commands, "test-evil")
	_, out, errs := run(t, "test-evil")
	if out != "a\tx?[2J?y\n" || errs != "x?[2J?y\n" {
		t.Errorf("out = %q, err = %q", out, errs)
	}
	_, out, _ = run(t, "test-evil", "--json")
	var doc struct{ Data string }
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Data != evil {
		t.Errorf("JSON must keep the real name: %q, %v", out, err)
	}
	if _, _, errs := run(t, "no\x1b[2Jcommand"); strings.Contains(errs, "\x1b") {
		t.Errorf("unknown command: %q", errs)
	}
}
