package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// KeepStates is how many saved states a project keeps.
const KeepStates = 20

// ProjectState is a saved known-good state. State is opaque JSON.
type ProjectState struct {
	ID          int64     `json:"id"`
	Root        string    `json:"root"`
	SavedAt     time.Time `json:"saved_at"`
	ConfirmedAt time.Time `json:"confirmed_at"`
	Source      string    `json:"source"` // up | mark
	Note        string    `json:"note,omitempty"`
	State       []byte    `json:"-"`
}

// SaveProjectState stores a state and drops the project's oldest ones
// beyond KeepStates.
func (s *Store) SaveProjectState(ctx context.Context, p ProjectState) (int64, error) {
	ms := p.SavedAt.UnixMilli()
	res, err := s.db.ExecContext(ctx, `INSERT INTO project_states(root, saved_at, confirmed_at, source, note, state) VALUES (?, ?, ?, ?, ?, ?)`,
		p.Root, ms, ms, p.Source, p.Note, string(p.State))
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM project_states WHERE root = ? AND id NOT IN
		(SELECT id FROM project_states WHERE root = ? ORDER BY confirmed_at DESC, id DESC LIMIT ?)`, p.Root, p.Root, KeepStates)
	return id, err
}

// ConfirmProjectState notes that a saved state was seen working again.
func (s *Store) ConfirmProjectState(ctx context.Context, id int64, at time.Time, note string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE project_states SET confirmed_at = ?, note = CASE WHEN ? = '' THEN note ELSE ? END WHERE id = ?`,
		at.UnixMilli(), note, note, id)
	return err
}

const stateColumns = `SELECT id, root, saved_at, confirmed_at, source, note, state FROM project_states `

func scanState(scan func(...any) error) (ProjectState, error) {
	var p ProjectState
	var saved, confirmed int64
	var state string
	err := scan(&p.ID, &p.Root, &saved, &confirmed, &p.Source, &p.Note, &state)
	p.SavedAt, p.ConfirmedAt, p.State = time.UnixMilli(saved), time.UnixMilli(confirmed), []byte(state)
	return p, err
}

// ProjectStates returns a project's saved states, most recently working first.
func (s *Store) ProjectStates(ctx context.Context, root string) ([]ProjectState, error) {
	rows, err := s.db.QueryContext(ctx, stateColumns+`WHERE root = ? ORDER BY confirmed_at DESC, id DESC`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectState{}
	for rows.Next() {
		p, err := scanState(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProjectStateByID returns one of root's saved states.
func (s *Store) ProjectStateByID(ctx context.Context, root string, id int64) (ProjectState, error) {
	p, err := scanState(s.db.QueryRowContext(ctx, stateColumns+`WHERE root = ? AND id = ?`, root, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return p, fmt.Errorf("%w: no saved state %d for this project", ErrNotFound, id)
	}
	return p, err
}
