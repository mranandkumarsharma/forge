// Package safefile reads files that Forge did not write, such as those of a
// project someone downloaded. A name in a project can lead to a named pipe,
// on which a plain read waits for ever, or through a link to a device that
// never ends.
package safefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// ErrTooLarge means the file is larger than the caller's limit.
var ErrTooLarge = errors.New("file is too large")

// Open opens a regular file for reading. Links are followed.
func Open(path string) (*os.File, error) {
	// O_NONBLOCK: opening a pipe returns at once instead of waiting for a
	// writer. It has no effect on regular files.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Read returns a regular file's contents, up to limit bytes.
func Read(path string, limit int64) ([]byte, error) {
	f, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: %w (limit %d bytes)", path, ErrTooLarge, limit)
	}
	return b, nil
}
