package store

import (
	"context"
	"encoding/json"
	"time"
)

// ActionRecord is one executed action in the audit log.
type ActionRecord struct {
	ID         int64            `json:"id"`
	PlanID     string           `json:"plan_id"`
	Kind       string           `json:"kind"`
	Title      string           `json:"title"`
	ExecutedAt time.Time        `json:"executed_at"`
	OK         bool             `json:"ok"`
	Steps      []ActionStepLine `json:"steps"`
}

// ActionStepLine is the outcome of one step.
type ActionStepLine struct {
	Description string `json:"description"`
	OK          bool   `json:"ok"`
	Detail      string `json:"detail,omitempty"`
}

// RecordAction appends to the audit log.
func (s *Store) RecordAction(ctx context.Context, r ActionRecord) (int64, error) {
	steps, err := json.Marshal(r.Steps)
	if err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO actions(plan_id, kind, title, executed_at, ok, steps) VALUES (?, ?, ?, ?, ?, ?)`,
		r.PlanID, r.Kind, r.Title, r.ExecutedAt.UnixMilli(), r.OK, string(steps))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ActionHistory returns the most recent actions, newest first.
func (s *Store) ActionHistory(ctx context.Context, limit int) ([]ActionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, plan_id, kind, title, executed_at, ok, steps FROM actions ORDER BY executed_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActionRecord{}
	for rows.Next() {
		var r ActionRecord
		var ts int64
		var steps string
		if err := rows.Scan(&r.ID, &r.PlanID, &r.Kind, &r.Title, &ts, &r.OK, &steps); err != nil {
			return nil, err
		}
		r.ExecutedAt = time.UnixMilli(ts)
		if err := json.Unmarshal([]byte(steps), &r.Steps); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
