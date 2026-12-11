package agent

import (
	"os"
	"os/exec"
	"path/filepath"
)

// runPlutil validates a plist with macOS's plutil when available.
func runPlutil(b []byte) ([]byte, error) {
	if _, err := exec.LookPath("plutil"); err != nil {
		return nil, nil
	}
	dir, _ := os.MkdirTemp("", "plist")
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "x.plist")
	os.WriteFile(p, b, 0o600)
	return exec.Command("plutil", "-lint", p).CombinedOutput()
}
