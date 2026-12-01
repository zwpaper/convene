-- name: UpsertExternalRef :one
INSERT INTO external_refs (
    entity_type, entity_id, provider, external_id, external_url, metadata, created_at, updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(entity_type, entity_id, provider, external_id) DO UPDATE SET
    external_url = excluded.external_url,
    metadata = excluded.metadata,
    updated_at = excluded.updated_at
RETURNING *;

-- name: ListExternalRefsByEntity :many
SELECT *
FROM external_refs
WHERE entity_type = ? AND entity_id = ?
ORDER BY provider ASC, external_id ASC;

-- name: GetExternalRefByProviderID :one
SELECT *
FROM external_refs
WHERE provider = ? AND external_id = ? AND entity_type = ?;

-- name: DeleteExternalRef :execrows
DELETE FROM external_refs
WHERE entity_type = ? AND entity_id = ? AND provider = ? AND external_id = ?;

-- name: GetIdempotencyKey :one
SELECT *
FROM idempotency_keys
WHERE actor_id = ? AND key = ?;

-- name: InsertIdempotencyKey :one
INSERT INTO idempotency_keys (
    actor_id, key, method, path, request_hash, response_status, response_body, created_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?
)
RETURNING *;

-- name: DeleteExpiredIdempotencyKeys :execrows
DELETE FROM idempotency_keys
WHERE created_at < ?;
