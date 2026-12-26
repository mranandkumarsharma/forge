package projcheck

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestEnvPipeIsNotRead(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := EnvNames(p); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a pipe was reported as an empty env file")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("EnvNames blocked on a pipe")
	}
}
