//go:build darwin

package platform

import "golang.org/x/sys/unix"

// OSVersion returns the macOS product version, e.g. "15.2".
func OSVersion() (string, error) { return unix.Sysctl("kern.osproductversion") }
