// Package domain holds Forge's core types. It must not depend on collectors,
// the CLI, or the store.
package domain

import (
	"errors"
	"time"
)

// Unknown is the display value for a field Forge could not observe.
// It is distinct from an empty value, which means "observed and empty".
const Unknown = "unknown"

// WarningKind classifies why a collector could not fully observe something.
type WarningKind string

const (
	WarnUnsupported      WarningKind = "unsupported"
	WarnUnavailable      WarningKind = "unavailable"
	WarnPermissionDenied WarningKind = "permission_denied"
	WarnTimeout          WarningKind = "timeout"
	WarnInternal         WarningKind = "internal_error"
)

// Sentinel errors collectors wrap so the runner can classify failures.
var (
	ErrUnsupported      = errors.New("unsupported on this platform")
	ErrUnavailable      = errors.New("source unavailable")
	ErrPermissionDenied = errors.New("permission denied")
)

// Warning is a non-fatal limitation observed during collection.
type Warning struct {
	Collector string      `json:"collector"`
	Kind      WarningKind `json:"kind"`
	Message   string      `json:"message"`
}

// RunStatus is the overall outcome of one collector run.
type RunStatus string

const (
	RunOK      RunStatus = "ok"      // completed with no warnings
	RunPartial RunStatus = "partial" // completed with warnings
	RunFailed  RunStatus = "failed"  // returned an error; results unusable
)

// CollectorRun records how one collector run went. It is persisted to
// collector_runs and shown by `forge doctor`.
type CollectorRun struct {
	Collector string        `json:"collector"`
	Status    RunStatus     `json:"status"`
	FailKind  WarningKind   `json:"fail_kind,omitempty"`
	Error     string        `json:"error,omitempty"`
	StartedAt time.Time     `json:"started_at"`
	Duration  time.Duration `json:"duration_ns"`
	Records   int           `json:"records"`
	Warnings  []Warning     `json:"warnings,omitempty"`
}
