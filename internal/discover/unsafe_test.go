package discover

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// within fails the test if fn does not return, which is how reading a pipe
// nobody writes to shows itself.
func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s blocked", what)
	}
}

// Some password managers offer .env as a named pipe, and a downloaded
// project can contain a link to a device. Neither may hang Forge.
func TestPipesAreNotRead(t *testing.T) {
	for _, name := range []string{".env", "package.json", "Procfile", "compose.yaml"} {
		root := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(root, name), 0o600); err != nil {
			t.Fatal(err)
		}
		within(t, "Suggest with "+name+" as a pipe", func() { Suggest(root) })
		within(t, "Runnables with "+name+" as a pipe", func() { Runnables(root) })
	}
}

// The user confirms a command by reading it, so a Procfile line that would
// look different on screen is not offered.
func TestProcfileHiddenCharacters(t *testing.T) {
	root := t.TempDir()
	lines := []string{
		"web: ./web --port 3000",
		"escape: ./safe \x1b[2K\x1b[1G ./evil",
		"return: ./evil\r./safe",
		"reorder: ./safe \u202e live/.",
		"na\u200bme: ./safe",
		"accent: ./démarrer",
	}
	if err := os.WriteFile(filepath.Join(root, "Procfile"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range Runnables(root) {
		got = append(got, r.Name)
	}
	if strings.Join(got, " ") != "web accent" {
		t.Errorf("offered %q, want only web and accent", got)
	}
}
