-- Known-good project states, compared by `forge diff`. The state holds
-- versions, hashes, and variable names; never values or file contents.
CREATE TABLE project_states (
    id           INTEGER PRIMARY KEY,
    root         TEXT    NOT NULL,
    saved_at     INTEGER NOT NULL,
    confirmed_at INTEGER NOT NULL, -- last time the same state was saved again
    source       TEXT    NOT NULL, -- up | mark
    note         TEXT    NOT NULL DEFAULT '',
    state        TEXT    NOT NULL  -- JSON: baseline.State
);
CREATE INDEX project_states_root ON project_states(root, confirmed_at);
