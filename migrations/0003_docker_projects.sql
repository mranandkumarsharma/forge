CREATE TABLE docker_engine_snapshots (
    snapshot_id  INTEGER PRIMARY KEY REFERENCES snapshots(id) ON DELETE CASCADE,
    context      TEXT NOT NULL,
    endpoint     TEXT NOT NULL,
    kind         TEXT NOT NULL,
    version      TEXT NOT NULL,
    images       INTEGER NOT NULL,
    image_bytes  INTEGER NOT NULL,
    volumes      INTEGER NOT NULL
);

ALTER TABLE container_snapshots ADD COLUMN status TEXT NOT NULL DEFAULT '';
ALTER TABLE container_snapshots ADD COLUMN mounts TEXT NOT NULL DEFAULT '[]';
ALTER TABLE container_snapshots ADD COLUMN compose_project TEXT;
ALTER TABLE container_snapshots ADD COLUMN compose_service TEXT;
ALTER TABLE container_snapshots ADD COLUMN compose_working_dir TEXT;
