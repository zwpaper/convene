-- +goose Up
ALTER TABLE tasks ADD COLUMN parent_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_tasks_parent ON tasks(parent_task_id);
ALTER TABLE events ADD COLUMN parent_event_id INTEGER REFERENCES events(id);
ALTER TABLE events ADD COLUMN edited_at INTEGER;
ALTER TABLE events ADD COLUMN deleted_at INTEGER;
CREATE INDEX IF NOT EXISTS idx_events_parent ON events(parent_event_id);

-- +goose Down
DROP INDEX IF EXISTS idx_events_parent;
ALTER TABLE events DROP COLUMN deleted_at;
ALTER TABLE events DROP COLUMN edited_at;
ALTER TABLE events DROP COLUMN parent_event_id;
DROP INDEX IF EXISTS idx_tasks_parent;
ALTER TABLE tasks DROP COLUMN parent_task_id;
