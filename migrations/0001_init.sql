-- One row per collecting command invocation. Every observation belongs to a snapshot.
CREATE TABLE snapshots (
    id          INTEGER PRIMARY KEY,
    taken_at    INTEGER NOT NULL,          -- unix milliseconds
    command     TEXT    NOT NULL,          -- e.g. "inspect", "health"
    complete    INTEGER NOT NULL DEFAULT 0 -- 1 once all collector writes committed
);
CREATE INDEX snapshots_taken_at ON snapshots(taken_at);

CREATE TABLE collector_runs (
    id           INTEGER PRIMARY KEY,
    snapshot_id  INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    collector    TEXT    NOT NULL,
    status       TEXT    NOT NULL,          -- ok | partial | failed
    fail_kind    TEXT,
    error        TEXT,
    started_at   INTEGER NOT NULL,
    duration_ms  INTEGER NOT NULL,
    records      INTEGER NOT NULL,
    warnings     TEXT    NOT NULL DEFAULT '[]' -- JSON array
);
CREATE INDEX collector_runs_snapshot ON collector_runs(snapshot_id);

CREATE TABLE host_snapshots (
    snapshot_id     INTEGER PRIMARY KEY REFERENCES snapshots(id) ON DELETE CASCADE,
    os_version      TEXT    NOT NULL,
    arch            TEXT    NOT NULL,
    cpu_count       INTEGER NOT NULL,
    cpu_percent     REAL,                   -- NULL = not measured
    mem_total       INTEGER NOT NULL,
    mem_available   INTEGER
);

-- Process identity is (pid, start_time): PIDs are reused.
CREATE TABLE process_snapshots (
    snapshot_id   INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    pid           INTEGER NOT NULL,
    start_time    INTEGER NOT NULL,         -- unix milliseconds
    ppid          INTEGER NOT NULL,
    uid           INTEGER NOT NULL,
    name          TEXT    NOT NULL,
    exe_path      TEXT,                     -- NULL = not visible
    cwd           TEXT,                     -- NULL = not visible
    cpu_percent   REAL,
    rss_bytes     INTEGER,
    PRIMARY KEY (snapshot_id, pid, start_time)
);

CREATE TABLE listening_ports (
    snapshot_id   INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    protocol      TEXT    NOT NULL,         -- tcp | udp
    address       TEXT    NOT NULL,
    port          INTEGER NOT NULL,
    pid           INTEGER,                  -- NULL = owner not visible
    process_start INTEGER,
    source        TEXT    NOT NULL          -- lsof | netstat
);
CREATE INDEX listening_ports_snapshot ON listening_ports(snapshot_id, port);

CREATE TABLE container_snapshots (
    snapshot_id    INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    docker_context TEXT    NOT NULL,
    container_id   TEXT    NOT NULL,
    name           TEXT    NOT NULL,
    image          TEXT    NOT NULL,
    state          TEXT    NOT NULL,
    health         TEXT,
    ports          TEXT    NOT NULL DEFAULT '[]', -- JSON array of bindings
    PRIMARY KEY (snapshot_id, container_id)
);

CREATE TABLE projects (
    root        TEXT PRIMARY KEY,
    markers     TEXT    NOT NULL,           -- JSON array, e.g. ["go.mod",".git"]
    first_seen  INTEGER NOT NULL,
    last_seen   INTEGER NOT NULL
);

CREATE TABLE findings (
    id           INTEGER PRIMARY KEY,
    finding_id   TEXT    NOT NULL,          -- <rule-id>:<hash of subject key>
    snapshot_id  INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    rule_id      TEXT    NOT NULL,
    severity     TEXT    NOT NULL,
    title        TEXT    NOT NULL,
    explanation  TEXT    NOT NULL,
    evidence     TEXT    NOT NULL,          -- JSON
    confidence   TEXT    NOT NULL,
    next_step    TEXT    NOT NULL
);
CREATE INDEX findings_finding_id ON findings(finding_id, snapshot_id);

CREATE TABLE relationships (
    snapshot_id  INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    from_kind    TEXT    NOT NULL,
    from_key     TEXT    NOT NULL,
    to_kind      TEXT    NOT NULL,
    to_key       TEXT    NOT NULL,
    relation     TEXT    NOT NULL,
    evidence     TEXT    NOT NULL,          -- JSON
    confidence   TEXT    NOT NULL
);
CREATE INDEX relationships_snapshot ON relationships(snapshot_id);
