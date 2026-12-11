ALTER TABLE host_snapshots ADD COLUMN mem_pressure INTEGER;

CREATE TABLE filesystem_snapshots (
    snapshot_id     INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    mount_point     TEXT    NOT NULL,
    device          TEXT    NOT NULL,
    fs_type         TEXT    NOT NULL,
    read_only       INTEGER NOT NULL,
    total_bytes     INTEGER NOT NULL,
    used_bytes      INTEGER NOT NULL,
    available_bytes INTEGER NOT NULL,
    PRIMARY KEY (snapshot_id, mount_point)
);

CREATE TABLE dir_usage (
    snapshot_id     INTEGER NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
    path            TEXT    NOT NULL,
    allocated_bytes INTEGER NOT NULL,
    files           INTEGER NOT NULL,
    complete        INTEGER NOT NULL,
    unreadable      INTEGER NOT NULL,
    stop_reason     TEXT,
    PRIMARY KEY (snapshot_id, path)
);
CREATE INDEX dir_usage_path ON dir_usage(path, snapshot_id);

ALTER TABLE listening_ports ADD COLUMN family TEXT NOT NULL DEFAULT '';
