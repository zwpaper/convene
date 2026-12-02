# Convene — conventions

Cross-cutting rules for the HTTP API. Read this before the per-domain specs.

## Base path, bodies, time

- All routes are relative to the server root, e.g. `http://127.0.0.1:8080/api/v1/tasks`.
- Request bodies are JSON (`Content-Type: application/json`); responses are `application/json`.
- Errors are `application/problem+json` (RFC 9457).
- **Body limit:** 2 MiB. An unreadable or oversized body → `400 invalid_body`.
- **Timestamps** are Unix **milliseconds** as integers: `due_at`, `start_at`, `completed_at`,
  `deleted_at`, `created_at`, `updated_at`, `archived_at`.
- **Request ID:** send `X-Request-Id` (≤128 chars) to correlate a call; the server echoes it and
  generates a UUIDv7 when absent. Errors include it as `request_id`.

## Identity headers

Every `/api/v1/*` route resolves a **local-first** caller identity from optional headers, falling
back to the server's local actor. No external identity provider is required.

| Header | Required | Meaning |
| --- | --- | --- |
| `X-Actor-Profile` | no | Directly specifies the 1D agent identity (overrides `X-Actor` and the default local actor). At most **one** value; must be non-empty, ≤64 chars, and contain no whitespace, control characters, `+`, or `]`. An empty or invalid value → `400 invalid_actor_profile`. |
| `X-Actor` | no | Human actor external id when `X-Actor-Profile` is omitted. Defaults to the server's local actor (`--actor`, else the OS user, else `local`). |
| `X-Actor-Name` | no | Human actor display name when `X-Actor-Profile` is omitted. Defaults to the sanitized `X-Actor` handle. |

Full identity resolution is in [`identity.md`](identity.md).

## Task references

`{ref}` in task routes accepts any of:

- a UUID (`018f…`),
- `TASK-<n>` (case-insensitive, e.g. `TASK-1`, `task-1`),
- `#<n>` (e.g. `#1`; URL-encode as `%231`).

An unknown ref → `404 not_found`.

## Optimistic concurrency (OCC)

- Every task carries an integer `version`, starting at `1`, incremented on each write.
- Task read responses and every successful task mutation set `ETag: "v<version>"`.
- `GET /api/v1/tasks/{ref}` honors `If-None-Match`; a match (`"v<version>"` or `*`) returns
  `304 Not Modified` with no body.
- **Mutating task endpoints require `If-Match`:** `PATCH /tasks/{ref}`, `DELETE /tasks/{ref}`, and
  the `/restore`, `/complete`, `/reopen`, `/assign`, `/unassign`, `/move` actions.
  - Missing header → `428 precondition_required` (`code: "precondition_required"`).
  - Malformed value (not `"v<positive-int>"`; a `W/` prefix and bare/unquoted tags are accepted) →
    `400 validation_error`.
  - Stale value → `412 version_conflict` with `hint` and a `current` field holding the full latest
    `TaskView`. Read `current.version`, reconcile, and retry **once** with
    `If-Match: "v<current.version>"`.
- Projects, labels, comments, dependencies, and external refs do **not** use OCC.

## Idempotency

`Idempotency-Key` is supported on these routes:

- `POST /api/v1/tasks`
- `POST /api/v1/tasks/bulk/create`
- `POST /api/v1/tasks/{ref}/comments`
- `POST /api/v1/tasks/{ref}/labels`
- `POST /api/v1/tasks/{ref}/dependencies`

Keys are scoped per actor.

- Same actor + same key + identical method/path/body ⇒ the original response is replayed with the
  original status, an `Idempotency-Replayed: true` header, and `ETag` when the body has a `version`.
- Same actor + same key + a different request ⇒ `422 idempotency_key_mismatch`.
- A different actor may reuse the same key independently.

`POST /api/v1/labels` (the standalone label endpoint) does **not** accept `Idempotency-Key`.

## Errors (RFC 9457)

```json
{
  "type": "https://convene.invalid/problems/version_conflict",
  "title": "Version Conflict",
  "status": 412,
  "detail": "version conflict: expected v1, actual v2",
  "instance": "/api/v1/tasks/TASK-1",
  "code": "version_conflict",
  "hint": "Inspect current, merge changes, and retry with If-Match: \"v2\"",
  "request_id": "018f…",
  "current": { "…TaskView…" }
}
```

`type` is `https://convene.invalid/problems/<code>`. `details` (object) and `current` (TaskView)
appear where noted.

| HTTP | `code` | Meaning |
| --- | --- | --- |
| `400` | `validation_error` | Bad field/ref/sort/filter; may include `details`. |
| `400` | `invalid_json` | Body missing or malformed JSON. |
| `400` | `invalid_body` | Body unreadable or larger than 2 MiB. |
| `400` | `invalid_actor_profile` | Empty, duplicate, or invalid `X-Actor-Profile`. |
| `401` | `unauthorized` | Internal invariant: the request reached a handler without a resolved caller. |
| `404` | `not_found` | Unknown task, project, label, or external ref. |
| `409` | `conflict` | Duplicate project key, duplicate external ref, label rename collision, restoring a non-deleted task, or editing/deleting a non-comment. |
| `412` | `version_conflict` | Stale `If-Match`; includes `hint` and `current`. |
| `422` | `dependency_cycle` | Dependency edge would create a cycle. |
| `422` | `hierarchy_cycle` | A `parent_task_id` change would make a task its own ancestor. |
| `422` | `idempotency_key_mismatch` | `Idempotency-Key` reused with a different request. |
| `428` | `precondition_required` | Missing `If-Match` on a mutating endpoint. |
| `500` | `internal_error` | Unexpected server failure. |
| `500` | `identity_resolution_failed` | Identity middleware could not persist/resolve the caller. |
| `503` | `shutting_down` | The server is shutting down; a `/wait` call was cancelled (`Retry-After: 2`). |
