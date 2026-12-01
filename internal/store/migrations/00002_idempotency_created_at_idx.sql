-- +goose Up
CREATE INDEX IF NOT EXISTS idx_idempotency_keys_created_at ON idempotency_keys(created_at);

-- +goose Down
DROP INDEX IF EXISTS idx_idempotency_keys_created_at;
