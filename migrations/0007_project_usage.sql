-- Combined CPU and memory of each project's processes per snapshot, so
-- per-project usage can be charted even though only some processes are kept.
CREATE TABLE project_usage (
    snapshot_id  INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    root         TEXT    NOT NULL,
    cpu_percent  REAL,              -- sum over the project's processes; NULL if not sampled
    rss_bytes    INTEGER NOT NULL,
    processes    INTEGER NOT NULL,
    PRIMARY KEY (snapshot_id, root)
);
CREATE INDEX project_usage_root ON project_usage(root, snapshot_id);
