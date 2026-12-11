-- Audit log of executed actions. Every change Forge makes is recorded here.
CREATE TABLE actions (
    id          INTEGER PRIMARY KEY,
    plan_id     TEXT    NOT NULL,
    kind        TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    executed_at INTEGER NOT NULL,
    ok          INTEGER NOT NULL,
    steps       TEXT    NOT NULL -- JSON: description, ok, error per step
);
CREATE INDEX actions_executed_at ON actions(executed_at);
