-- name: UpsertPrincipal :one
INSERT INTO principals (
    id, kind, source, external_id, handle, display_name, avatar_url, created_at, updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(source, external_id) DO UPDATE SET
    kind = excluded.kind,
    handle = excluded.handle,
    display_name = excluded.display_name,
    avatar_url = excluded.avatar_url,
    updated_at = excluded.updated_at
RETURNING *;

-- name: GetPrincipalByID :one
SELECT * FROM principals WHERE id = ?;

-- name: GetPrincipalByExternal :one
SELECT * FROM principals WHERE source = ? AND external_id = ?;

-- name: UpsertActor :one
INSERT INTO actors (
    id, principal_id, profile, handle, display_name, avatar_url, created_at, updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?
)
ON CONFLICT(principal_id, COALESCE(profile, '')) DO UPDATE SET
    handle = excluded.handle,
    display_name = excluded.display_name,
    avatar_url = excluded.avatar_url,
    updated_at = excluded.updated_at
RETURNING *;

-- name: GetActorByID :one
SELECT * FROM actors WHERE id = ?;

-- name: GetActorByPrincipalAndProfile :one
SELECT * FROM actors
WHERE principal_id = ?
  AND COALESCE(profile, '') = COALESCE(sqlc.narg(profile), '');

-- name: ListActorsByPrincipal :many
SELECT * FROM actors WHERE principal_id = ? ORDER BY created_at ASC;

-- name: ListActorDetailsByIDs :many
SELECT
    a.id,
    a.principal_id,
    p.kind AS principal_kind,
    a.handle,
    a.display_name,
    a.profile,
    p.handle AS principal_handle,
    a.avatar_url
FROM actors a
JOIN principals p ON p.id = a.principal_id
WHERE a.id IN (sqlc.slice('ids'));
