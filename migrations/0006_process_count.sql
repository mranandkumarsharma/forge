-- Snapshots store only the processes history uses (port owners, project
-- members, top consumers); the full count is kept here for charts.
ALTER TABLE snapshots ADD COLUMN process_count INTEGER;
