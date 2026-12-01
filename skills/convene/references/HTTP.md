# Convene HTTP API reference

Exact reference for the HTTP surface served by `convened`. It mirrors
`internal/httpapi/server.go` and the handlers in `internal/httpapi/handlers_*.go`.

## Conventions

- **Base path.** All endpoints below are relative to the server root, e.g. `https://convene.<tailnet>.ts.net/api/v1/tasks`.
- **Request/response bodies.** JSON (`Content-Type: application/json`). Errors use
  `application/problem+json` (RFC 9457). Responses set `Content-Type: application/json`.
- **Body limit.** Request bodies are capped at 2 MiB; exceeding it (or an unreadable body) yields
  `400 invalid_body`.
- **Timestamps.** All time fields are Unix **milliseconds** as integers (`due_at`, `start_at`,
  `completed_at`, `deleted_at`, `created_at`, `updated_at`, `archived_at`).
- **Request ID.** Send `X-Request-Id` (≤128 chars) to correlate a call; the server echoes it and
  generates a UUIDv7 when absent. Errors include it as `request_id`.
- **Health.** `GET /healthz` is unauthenticated and returns `200 {"status":"ok"}`.
- **Authentication.** Every `/api/v1/*` route is protected; see below.

## Authentication and identity

`convened` only trusts requests that originate from a **loopback** remote address and carry
Tailscale identity headers, so front it with Tailscale Serve.

| Header | Required | Meaning |
| --- | --- | --- |
| `Tailscale-User-Login` | yes | Human login injected by Tailscale, e.g. `alice@tailnet.ts.net`. Missing ⇒ `401 unauthorized`. |
| `X-Actor-Profile` | optional | Names the acting agent. At most **one** header value; must be non-empty, ≤64 chars, and contain no whitespace, control characters, `+`, or `]`. |
| `Tailscale-User-Name` | optional | Human display name (RFC 2047 encoded words are decoded). |
| `Tailscale-User-Profile-Pic` | optional | Human avatar URL. |

Derived identity, returned as `{actor, principal}` by `GET /api/v1/me`:

- **Principal** — `kind: "human"`, `source: "tailscale"`, `external_id` = full login, `handle` =
  login local-part (before `@`) or the whole login if no `@`, `display_name` = decoded
  `Tailscale-User-Name` or the handle.
- **Actor** — with `X-Actor-Profile: p`: `handle` = `<human-handle>/p`, `display_name` = `p`,
  `avatar_url` = null. Without the header: `handle` = `<human-handle>`, `display_name` = the
  principal display name, `avatar_url` = the human avatar.

Auth failures return `401` with a problem body:

| Condition | `code` |
| --- | --- |
| Tailscale identity mode not enabled | `identity_mode_disabled` |
| Remote address is not loopback | `untrusted_remote` |
| `Host` does not match configured `--tailscale-host` | `host_mismatch` |
| Missing `Tailscale-User-Login` | `unauthorized` |
| `X-Actor-Profile` duplicated or invalid | `invalid_actor_profile` (`400`) |
| Identity persistence failed | `identity_resolution_failed` (`500`) |

## Task references

`{ref}` in task routes accepts any of:

- a UUID (`018f…`),
- `TASK-<n>` (case-insensitive, e.g. `TASK-1`, `task-1`),
- `#<n>` (e.g. `#1`; URL-encode as `%231`).

An unknown ref returns `404 not_found`.

## Optimistic concurrency (OCC)

- Every task carries an integer `version`, starting at `1` and incrementing on each write.
- Read responses and every successful task mutation set `ETag: "v<version>"`.
- `GET /api/v1/tasks/{ref}` honors `If-None-Match`; a match (`"v<version>"` or `*`) returns
  `304 Not Modified` with no body.
- **Mutating endpoints require `If-Match`:** `PATCH /tasks/{ref}`, `DELETE /tasks/{ref}`, and the
  `/complete`, `/reopen`, `/assign`, `/unassign`, `/move` actions.
  - Missing header ⇒ `428 precondition_required` (`code: "precondition_required"`).
  - Malformed value (not `"v<positive-int>"`; a `W/` prefix and bare/unquoted tags are accepted) ⇒
    `400 validation_error`.
  - Stale value ⇒ `412 version_conflict` with `hint` and a `current` field holding the full latest
    task. Read `current.version`, reconcile, and retry once with `If-Match: "v<current.version>"`.

## Idempotency

`POST /api/v1/tasks` accepts an `Idempotency-Key` header. Keys are scoped per actor.

- Same actor + same key + identical method/path/body ⇒ the original response is replayed with the
  original status, an `Idempotency-Replayed: true` header, and `ETag` when the body has a `version`.
- Same actor + same key + different request ⇒ `422 idempotency_key_mismatch`.
- A different actor may reuse the same key independently.

## Objects

### TaskView

```json
{
  "id": "018f…", "number": 1, "readable_id": "TASK-1", "project_id": "018f…",
  "title": "…", "description": "…",
  "status": "todo", "priority": 0, "assignee_id": null,
  "due_at": null, "start_at": null, "position": 1.0, "version": 1,
  "created_by": "…", "updated_by": "…",
  "created_at": 1700000000000, "updated_at": 1700000000000, "completed_at": null,
  "is_blocked": false,
  "labels": [], "dependencies": [], "external_refs": []
}
```

- `deleted_at` appears only when set (soft-deleted tasks).
- `is_blocked` is **derived** (see Gotchas): true when the task depends on any non-`done`,
  non-`cancelled` task. It is read-only.
- `labels`, `dependencies`, `external_refs` are omitted unless requested via `?include=` (or set on
  create).
- `priority` is an integer `0`–`4`. `status` ∈ `backlog | todo | in_progress | done | cancelled`.

### Event

```json
{"id": 42, "type": "comment.created", "entity_type": "task", "entity_id": "018f…",
 "task_id": "018f…", "actor_id": "…", "category": "comment",
 "payload": "{\"body\":\"…\"}", "created_at": 1700000000000}
```

`payload` is a JSON **string**. Event `type`s include `task.created`, `task.updated`,
`task.status_changed`, `task.assigned`, `task.moved`, `task.deleted`, `task.labels_added`,
`task.label_removed`, `task.dependency_added`, `task.dependency_removed`,
`task.external_ref_upserted`, and `comment.created`. `category` ∈ `comment | activity | system`.

### Project

```json
{"id": "018f…", "key": "CONV", "name": "Convene", "description": "…",
 "created_by": "…", "created_at": 1700000000000, "updated_at": 1700000000000, "archived_at": null}
```

### Label

```json
{"id": "018f…", "name": "urgent", "color": null, "created_at": 1700000000000}
```

### ExternalRef

```json
{"entity_type": "task", "entity_id": "018f…", "provider": "github",
 "external_id": "org/repo#42", "external_url": "https://…", "metadata": "{\"pr\":42}",
 "created_at": 1700000000000, "updated_at": 1700000000000}
```

`metadata` is a JSON **string** (defaults to `{}`).

## Endpoints

### Identity

| Method & path | Body | Success | Notes |
| --- | --- | --- | --- |
| `GET /api/v1/me` | — | `200 {actor, principal}` | No `can`/capabilities field. |
| `GET /api/v1/actors` | — | `200 {actors:[Actor…]}` | All known actors, oldest first. |

### Projects

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/projects` | `{key, name, description?}` | `201 Project` |
| `POST /api/v1/projects/query` | `{include_archived?}` (optional) | `200 {projects:[Project…]}` |
| `GET /api/v1/projects/{id}` | — | `200 Project` |
| `PATCH /api/v1/projects/{id}` | `{name?, description?, archived?}` | `200 Project` |

- `{id}` accepts a project UUID **or** key.
- `key` is required, ≤32 chars, no whitespace/control characters; `name` is required. A duplicate
  key ⇒ `409 conflict`.
- `archived:true` stamps `archived_at`; `archived:false` clears it.
- No `If-Match` / OCC on projects.

### Labels

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/labels` | `{name, color?}` | `201 Label` |
| `POST /api/v1/labels/query` | `{}` (optional) | `200 {labels:[Label…]}` |

`name` is required; creating an existing name updates its color.

### Tasks

| Method & path | Body | Success | OCC |
| --- | --- | --- | --- |
| `POST /api/v1/tasks` | `CreateTask` | `201 TaskView` | no (idempotent via header) |
| `POST /api/v1/tasks/query` | `TaskQuery` | `200 {tasks, next_cursor?, has_more}` | no |
| `GET /api/v1/tasks/{ref}` | — | `200 TaskView` | `If-None-Match` → 304 |
| `PATCH /api/v1/tasks/{ref}` | `PatchTask` | `200 TaskView` | **`If-Match` required** |
| `DELETE /api/v1/tasks/{ref}` | — | `200 TaskView` | **`If-Match` required** |

`CreateTask` body:

| Field | Type | Notes |
| --- | --- | --- |
| `project_id` | string | required; UUID or project key. |
| `title` | string | required, non-empty. |
| `description` | string | optional. |
| `status` | enum | optional; default `todo`. |
| `priority` | int | optional; `0`–`4`, default `0`. |
| `assignee_id` | string | optional; must be an existing actor ID. |
| `due_at` / `start_at` | int | optional; epoch ms. |
| `position` | number | optional; defaults to end of the target status column. |
| `labels` | []string | optional; created if missing and attached. |

Attribution fields (`created_by`, `updated_by`, `actor_id`) in the body are **ignored**.

`PatchTask` body (all optional; omitted fields are unchanged): `title`, `description`, `status`,
`priority`, `assignee_id` (send `null` to unassign), `due_at` (nullable), `start_at` (nullable),
`position`. Setting `status` to/from `done` maintains `completed_at` automatically.

`DELETE /api/v1/tasks/{ref}` is a **soft delete**: the task is returned (with `deleted_at`) and
subsequent reads return `404`.

`TaskQuery` body (all optional):

| Field | Type | Notes |
| --- | --- | --- |
| `project_id` | string | UUID or project key. |
| `statuses` | []enum | match any. |
| `priorities` | []int | match any. |
| `tags` | []string | label names. |
| `tag_mode` | `"any"` \| `"all"` | default `any`. |
| `assignee_id` | string | actor ID. |
| `assignee_me` | bool | resolves to the caller's actor; conflicts with `unassigned`/`assignee_id`. |
| `unassigned` | bool | only tasks with no assignee. |
| `due` | enum | `overdue` \| `today` \| `week` \| `month`. |
| `due_before` / `due_after` | int | epoch ms bounds. |
| `blocked` | bool | filter by derived blocking state. |
| `query` | string | full-text search over title/description. |
| `sort` | string | `created_at`\|`updated_at`\|`due_at`\|`priority`\|`position`\|`number`, optionally `:<asc\|desc>`; also `"<col> <dir>"`. |
| `order` | `"asc"` \| `"desc"` | used when `sort` omits a direction. |
| `limit` | int | default 50, max 200. |
| `cursor` | string | `next_cursor` from a prior page (must match sort). |

### Task actions

All require `If-Match`.

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/complete` | `{}` (optional) | `200 TaskView` (sets `status=done`, `completed_at`) |
| `POST /api/v1/tasks/{ref}/reopen` | `{status?}` | `200 TaskView` (status ∈ `backlog`\|`todo`\|`in_progress`; default `todo`; clears `completed_at`) |
| `POST /api/v1/tasks/{ref}/assign` | `{assignee_id?, me?}` | `200 TaskView` (`me:true` assigns to the caller's actor) |
| `POST /api/v1/tasks/{ref}/unassign` | `{}` (optional) | `200 TaskView` (clears assignee) |
| `POST /api/v1/tasks/{ref}/move` | `{status?, before?, after?, position?}` | `200 TaskView` |

`MoveTask`: `before`/`after` name sibling tasks in the target column (mutually exclusive or ordered
`after` → `before`); `position` sets an explicit fractional position. Anchors must belong to the
target project/status and may not be the moved task.

### Task labels

| Method & path | Body | Success | OCC |
| --- | --- | --- | --- |
| `POST /api/v1/tasks/{ref}/labels` | `{labels:[string,…]}` | `200 {labels:[Label…]}` | no |
| `DELETE /api/v1/tasks/{ref}/labels/{label}` | — | `204 No Content` | no |

`{label}` is the label **name**.

### Task dependencies

| Method & path | Body | Success | OCC |
| --- | --- | --- | --- |
| `GET /api/v1/tasks/{ref}/dependencies` | — | `200 {dependencies:[TaskView…], dependents:[TaskView…]}` | no |
| `POST /api/v1/tasks/{ref}/dependencies` | `{depends_on}` (alias `depends_on_task_id`) | `201 {dependencies, dependents}` | no |
| `DELETE /api/v1/tasks/{ref}/dependencies/{other}` | — | `204 No Content` | no |

`depends_on` is a task ref. A new edge that would create a cycle ⇒ `422 dependency_cycle`.

### Comments, events, and wait

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/comments` | `{body}` | `201 Event` (`comment.created`) |
| `POST /api/v1/tasks/{ref}/events/query` | `{after?, category?, limit?}` | `200 {events:[Event…]}` |
| `POST /api/v1/tasks/{ref}/wait` | `{after?, timeout_ms?}` | `200 {reason, events}` |

- `body` is required and non-empty. `actor_id` in the body is ignored.
- Events query: `after` is the exclusive event-ID lower bound (default `0`; negative ⇒ `400`).
  `category` ∈ `comment`\|`activity`\|`system`. `limit` default 50, max 200.
- Wait: `after` exclusive lower bound; `timeout_ms` default 30000, capped at 60000, negative ⇒
  `400`. Returns `{"reason":"event","events":[…]}` when an event arrives, or
  `{"reason":"timeout","events":[]}` on expiry (still `200`).

### External refs

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/external-refs` | `{entity_type, entity_id, provider, external_id, external_url?, metadata?}` | `200 ExternalRef` |
| `POST /api/v1/external-refs/lookup` | `{provider, external_id, entity_type?}` | `200 ExternalRef` |

- `entity_type` ∈ `task`\|`project`; `entity_id` is a task ref or project UUID/key.
- `metadata` is arbitrary JSON, stored compacted.
- A `(provider, external_id, entity_type)` triple already linked elsewhere ⇒ `409 conflict`.
- Lookup defaults `entity_type` to `task`; a miss ⇒ `404 not_found`.

## Errors

Errors are RFC 9457 `application/problem+json`:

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
| `400` | `invalid_actor_profile` | Duplicate/invalid `X-Actor-Profile`. |
| `401` | `unauthorized` | Missing/invalid identity. |
| `401` | `identity_mode_disabled` / `untrusted_remote` / `host_mismatch` | Request not accepted by the identity middleware. |
| `404` | `not_found` | Unknown task, project, label, or external ref. |
| `409` | `conflict` | Duplicate project key or duplicate external ref. |
| `412` | `version_conflict` | Stale `If-Match`; includes `hint` and `current`. |
| `422` | `dependency_cycle` | Dependency edge would create a cycle. |
| `422` | `idempotency_key_mismatch` | `Idempotency-Key` reused with a different request. |
| `428` | `precondition_required` | Missing `If-Match` on a mutating endpoint. |
| `500` | `internal_error` | Unexpected server failure. |
| `500` | `identity_resolution_failed` | Identity middleware could not persist/resolve the caller. |
