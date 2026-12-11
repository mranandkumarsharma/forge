ALTER TABLE findings ADD COLUMN subject TEXT NOT NULL DEFAULT '{}'; -- JSON EntityRef
CREATE INDEX dir_usage_complete ON dir_usage(path, complete, snapshot_id);
