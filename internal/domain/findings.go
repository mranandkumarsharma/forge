package domain

import (
	"crypto/sha256"
	"encoding/hex"
)

// EntityKind names what an EntityRef points to.
type EntityKind string

const (
	EntityProcess   EntityKind = "process"   // key: pid@start-ms
	EntityListener  EntityKind = "listener"  // key: proto:address:port
	EntityContainer EntityKind = "container" // key: container ID
	EntityProject   EntityKind = "project"   // key: root path
	EntityPort      EntityKind = "port"      // key: proto:port
	EntityVolume    EntityKind = "volume"    // key: mount point
	EntityDirectory EntityKind = "directory" // key: path
	EntityHost      EntityKind = "host"      // key: "host"
)

// EntityRef identifies an observed entity. Label is for display only.
type EntityRef struct {
	Kind  EntityKind `json:"kind"`
	Key   string     `json:"key"`
	Label string     `json:"label"`
}

// Confidence states how strongly evidence supports a relationship or finding.
type Confidence string

const (
	ConfidenceHigh   Confidence = "high"   // directly observed (kernel, engine API)
	ConfidenceMedium Confidence = "medium" // inferred from one strong signal (e.g. working directory)
	ConfidenceLow    Confidence = "low"    // inferred indirectly (e.g. a parent process)
)

// Relationship links two entities with the evidence behind the link.
type Relationship struct {
	From       EntityRef  `json:"from"`
	To         EntityRef  `json:"to"`
	Relation   string     `json:"relation"` // owns | forwards | publishes | in_project
	Confidence Confidence `json:"confidence"`
	Evidence   []string   `json:"evidence"`
}

// Severity of a finding.
type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

// Rank orders severities: error > warning > info.
func (s Severity) Rank() int {
	switch s {
	case SeverityError:
		return 2
	case SeverityWarning:
		return 1
	}
	return 0
}

// Evidence is one observed fact supporting a finding.
type Evidence struct {
	Label  string `json:"label"`
	Value  string `json:"value"`
	Source string `json:"source"` // collector or config that produced it
}

// Finding is a deterministic, evidence-backed diagnosis.
type Finding struct {
	ID          string     `json:"id"` // stable: <rule-id>:<hash of subject key>
	RuleID      string     `json:"rule_id"`
	Severity    Severity   `json:"severity"`
	Title       string     `json:"title"`
	Explanation string     `json:"explanation"`
	Subject     EntityRef  `json:"subject"`
	Evidence    []Evidence `json:"evidence"`
	Confidence  Confidence `json:"confidence"`
	NextStep    string     `json:"next_step"` // always non-destructive
}

// FindingID returns the stable ID for a rule applied to a subject. The same
// problem on the same entity keeps the same ID across runs.
func FindingID(ruleID string, subject EntityRef) string {
	sum := sha256.Sum256([]byte(ruleID + "\x00" + string(subject.Kind) + "\x00" + subject.Key))
	return ruleID + ":" + hex.EncodeToString(sum[:3])
}
