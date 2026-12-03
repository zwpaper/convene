# Convene — tasks

Read [`conventions.md`](conventions.md) for task refs, OCC, and idempotency first.

## TaskView

```json
{
  "id": "018f…", "number": 1, "readable_id": "TASK-1", "project_id": "018f…",
  "parent_task_id": null, "title": "…", "description": "…",
  "status": "todo", "priority": 0, "assignee_id": null,
  "due_at": null, "start_at": null, "position": 1.0, "version": 1,
  "created_by": "…", "updated_by": "…",
  "created_at": 1700000000000, "updated_at": 1700000000000, "completed_at": null,
  "is_blocked": false, "last_event_id": 42,
  "created_by_actor": { …ActorSummary… }, "updated_by_actor": { …ActorSummary… },
  "assignee_actor": null,
  "labels": [], "dependencies": [], "dependents": [], "external_refs": [], "subtasks": []
}
```

- `deleted_at` appears only when set (soft-deleted tasks).
- `is_blocked` is **derived**: true when the task depends on any task that is not `done`/`cancelled`.
  It is read-only.
- `last_event_id` is the highest event ID on the task — use it directly as the `after` cursor for
  `/wait` and `/events/query` instead of issuing a separate read.
- `created_by_actor` / `updated_by_actor` / `assignee_actor` inline the relevant actors as
  `ActorSummary` objects (`{id, principal_id, kind, handle, display_name, profile, via, avatar_url}`).
  `kind` is `"human"` (`profile` and `via` are `null` under 1D identity);
  `assignee_actor` is always present (`null` when unassigned), the other two are omitted when
  unresolvable.
- `labels`, `dependencies`, `dependents`, `external_refs`, `subtasks` are omitted unless requested
  via `?include=` or set on create.
- `priority` is an integer `0`–`4`. `status` ∈ `backlog | todo | in_progress | done | cancelled`.

## Core endpoints

| Method & path | Body | Success | OCC / idempotency |
| --- | --- | --- | --- |
| `POST /api/v1/tasks` | `CreateTask` | `201 TaskView` | `Idempotency-Key` supported |
| `POST /api/v1/tasks/query` | `TaskQuery` | `200 {tasks, next_cursor?, has_more}` | — |
| `POST /api/v1/tasks/bulk/create` | `{tasks:[CreateTask,…]}` | `200 {results:[BulkItem…]}` | `Idempotency-Key` supported |
| `POST /api/v1/tasks/bulk/patch` | `{items:[{ref, if_match, …PatchTask}]}` | `200 {results:[BulkItem…]}` | per-item `if_match` |
| `POST /api/v1/tasks/bulk/complete` | `{items:[{ref, if_match}]}` | `200 {results:[BulkItem…]}` | per-item `if_match` |
| `GET /api/v1/tasks/{ref}` | — | `200 TaskView` | `If-None-Match` → `304` |
| `PATCH /api/v1/tasks/{ref}` | `PatchTask` | `200 TaskView` | **`If-Match` required** |
| `DELETE /api/v1/tasks/{ref}` | — | `200 TaskView` | **`If-Match` required** |

### `CreateTask`

| Field | Type | Notes |
| --- | --- | --- |
| `project_id` | string | required; UUID or project key. |
| `parent_task_id` | string | optional; a task ref — makes this a subtask. |
| `title` | string | required, non-empty. |
| `description` | string | optional. |
| `status` | enum | optional; default `todo`. |
| `priority` | int | optional; `0`–`4`, default `0`. |
| `assignee_id` | string | optional; must be an existing actor ID. |
| `due_at` / `start_at` | int | optional; epoch ms. `start_at` ≤ `due_at` (`400` otherwise). |
| `position` | number | optional; defaults to end of the target status column. |
| `labels` | []string | optional; created if missing and attached. |

Attribution fields (`created_by`, `updated_by`, `actor_id`) in the body are **ignored**.

```bash
curl -sS -D - -X POST "$CONVENE_URL/api/v1/tasks" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: create-task-001' \
  -d '{"project_id":"CONV","title":"Ship the HTTP docs","priority":1,"labels":["docs"]}'
# -> 201 Created, ETag: "v1"
```

### `TaskQuery`

| Field | Type | Notes |
| --- | --- | --- |
| `project_id` | string | UUID or project key. An unknown value ⇒ **`404 not_found`** (not an empty list). |
| `statuses` | []enum | match any; supplying it overrides the default closed-task exclusion. |
| `include_closed` | bool | include `done`/`cancelled` tasks. |
| `include_deferred` | bool | include future-deferred tasks (`start_at > now`). |
| `include_deleted` | bool | include soft-deleted tasks. |
| `parent_task_id` | string | only subtasks of this parent ref. |
| `top_level_only` | bool | only tasks without a parent; conflicts with `parent_task_id` (⇒ `400`). |
| `priorities` | []int | match any. |
| `tags` | []string | label names. |
| `tag_mode` | `"any"` \| `"all"` | default `any`. |
| `assignee_id` | string | actor ID. |
| `assignee_me` | bool | resolves to the caller's actor; conflicts with `unassigned`/`assignee_id` (⇒ `400`). |
| `unassigned` | bool | only tasks with no assignee. |
| `due` | enum | `overdue` \| `today` \| `week` \| `month` (windows interpreted in `tz`). |
| `due_before` / `due_after` | int | epoch ms bounds. |
| `start_before` / `start_after` | int | epoch ms bounds on `start_at`. |
| `tz` | string | IANA timezone (default `UTC`) for the `due` windows; storage stays UTC epoch ms. |
| `blocked` | bool | filter by derived blocking state. |
| `deferred` | bool | `true` ⇒ `start_at > now`; `false` ⇒ `start_at` null or ≤ now. |
| `ready` | bool | `true` ⇒ open, not deferred, and not blocked. |
| `query` | string | full-text search over title/description. |
| `sort` | string | `created_at`\|`updated_at`\|`due_at`\|`start_at`\|`priority`\|`position`\|`number`, optionally `:<asc\|desc>`; also `"<col> <dir>"`. |
| `order` | `"asc"` \| `"desc"` | used when `sort` omits a direction. |
| `limit` | int | default 50, max 200. |
| `cursor` | string | `next_cursor` from a prior page (must match sort). |
| `include` | []string | `labels`, `dependencies`, `external_refs`, `subtasks`. |

**Default visibility.** Unless overridden, a query **hides `done`/`cancelled` tasks** (use
`include_closed` or an explicit `statuses`) and **hides future-deferred tasks** with
`start_at > now` (use `include_deferred`, or `deferred:true|false` to control it explicitly).
Soft-deleted tasks are always hidden unless `include_deleted` is set.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"project_id":"CONV","statuses":["todo","in_progress"],"assignee_me":true,"ready":true,"tz":"Europe/Berlin","include":["subtasks"],"sort":"priority:desc","limit":50}'
```

Response: `{"tasks":[…],"next_cursor":"…","has_more":false}`. Each task carries inline actor
summaries and `last_event_id`. Follow `next_cursor` by echoing it back as `"cursor"` with the same
`sort` to page.

### `GetTask`

`GET /api/v1/tasks/{ref}`, where `{ref}` is a UUID, `TASK-<n>`, or `#<n>` (case-insensitive).
Capture the `ETag` — you need it for the next mutation.

```bash
curl -sS -D - "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
# ETag: "v3"
```

Add `?include=labels,dependencies,external_refs,subtasks` (comma-separated, repeatable) to inline
related collections. An unsupported include ⇒ `400 validation_error`. Send `If-None-Match: "v3"` to
get `304 Not Modified` when nothing changed. The body's `last_event_id` is the cursor for
`/events/query` and `/wait` — no extra read needed.

### `PatchTask`

All fields optional; omitted fields are unchanged: `parent_task_id` (send `null` to detach),
`title`, `description`, `status`, `priority`, `assignee_id` (send `null` to unassign), `due_at`
(nullable), `start_at` (nullable), `position`. Setting `status` to/from `done` maintains
`completed_at` automatically. A `parent_task_id` change that would make the task its own ancestor ⇒
`422 hierarchy_cycle`; `start_at > due_at` ⇒ `400`.

```bash
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'If-Match: "v3"' -d '{"status":"in_progress"}'
```

### `DeleteTask`

`DELETE /api/v1/tasks/{ref}` is a **soft delete**: the task is returned (with `deleted_at`) and
subsequent reads return `404`.

```bash
curl -sS -X DELETE "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'If-Match: "v4"'
```

## Task actions

All require `If-Match`. A successful action returns the updated `TaskView` with a new `ETag`.

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/complete` | `{}` (optional) | `200 TaskView` (sets `status=done`, `completed_at`) |
| `POST /api/v1/tasks/{ref}/reopen` | `{status?}` (optional) | `200 TaskView` (status ∈ `backlog`\|`todo`\|`in_progress`; default `todo`; clears `completed_at`) |
| `POST /api/v1/tasks/{ref}/assign` | `{assignee_id?, me?}` (**body required**) | `200 TaskView` (`me:true` assigns to the caller's actor) |
| `POST /api/v1/tasks/{ref}/unassign` | `{}` (optional) | `200 TaskView` (clears assignee) |
| `POST /api/v1/tasks/{ref}/move` | `{status?, before?, after?, position?}` (**body required**) | `200 TaskView` |
| `POST /api/v1/tasks/{ref}/restore` | `{}` (optional) | `200 TaskView` (clears `deleted_at`; `409 conflict` if not deleted) |

`assign`: an empty body is rejected (`400 invalid_json`); send `{}` or a field. If neither
`assignee_id` nor `me:true` resolves an actor ⇒ `400 validation_error`.

`move`: `before`/`after` name sibling tasks in the target column (mutually exclusive, or ordered
`after` → `before`); `position` sets an explicit fractional position. Anchors must belong to the
target project/status and may not be the moved task.

`restore`: reverses a soft delete; `{ref}` is resolved **including soft-deleted rows**, and the
task must currently be deleted (`409 conflict` otherwise).

```bash
# Complete / reopen
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/complete" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'If-Match: "v4"' -d '{}'
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/reopen" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'If-Match: "v5"' -d '{"status":"todo"}'

# Assign / unassign
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/assign" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'If-Match: "v6"' -d '{"me":true}'
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/unassign" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'If-Match: "v7"' -d '{}'

# Move — reorder and/or change status; anchor relative to a sibling
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/move" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'If-Match: "v8"' -d '{"status":"todo","after":"TASK-2"}'

# Restore a soft-deleted task
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/restore" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'If-Match: "v9"' -d '{}'
```

## Subtasks

A task with `parent_task_id` set is a subtask of that parent. Create or reparent with
`parent_task_id` (a task ref; `null` detaches), or list children with
`POST /tasks/query {"parent_task_id":"TASK-1"}` / `{"top_level_only":true}`. Inline a parent's
children with `?include=subtasks`. Reparenting that would create a parent/child cycle ⇒
`422 hierarchy_cycle`.

## Bulk operations

Bulk endpoints process up to **100** items independently and always return `200`; one item's
failure never aborts the rest. The envelope is `{"results":[{index, ok, status, task?, error?}]}`,
where a failed item carries `error` (`{status, code, title, detail, hint?, details?, current?}`).

| Method & path | Body | Notes |
| --- | --- | --- |
| `POST /api/v1/tasks/bulk/create` | `{tasks:[CreateTask,…]}` | `Idempotency-Key` supported; per-item `task` on success. |
| `POST /api/v1/tasks/bulk/patch` | `{items:[{ref, if_match, …PatchTask}]}` | each item needs its own `if_match`. |
| `POST /api/v1/tasks/bulk/complete` | `{items:[{ref, if_match}]}` | each item needs its own `if_match`. |

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/bulk/complete" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"items":[{"ref":"TASK-1","if_match":"v4"},{"ref":"TASK-2","if_match":"v2"}]}'
```

## Task labels

| Method & path | Body | Success | OCC / idempotency |
| --- | --- | --- | --- |
| `POST /api/v1/tasks/{ref}/labels` | `{labels:[string,…]}` | `200 {labels:[Label…]}` | `Idempotency-Key` supported |
| `DELETE /api/v1/tasks/{ref}/labels/{label}` | — | `204 No Content` | — |

`{label}` is the label **name**. Adding a label that is already attached is **idempotent**: the
call still returns `200` with the full label list, but **no duplicate `task.labels_added` event**
is emitted. Labels named in the request are created if they do not exist.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/labels" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: label-add-001' -d '{"labels":["ops","docs"]}'

curl -sS -X DELETE "$CONVENE_URL/api/v1/tasks/TASK-1/labels/ops" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

## Task dependencies

| Method & path | Body | Success | OCC / idempotency |
| --- | --- | --- | --- |
| `GET /api/v1/tasks/{ref}/dependencies` | — | `200 {dependencies:[TaskView…], dependents:[TaskView…]}` | — |
| `POST /api/v1/tasks/{ref}/dependencies` | `{depends_on}` (alias `depends_on_task_id`) | `201 {dependencies, dependents}` | `Idempotency-Key` supported |
| `DELETE /api/v1/tasks/{ref}/dependencies/{other}` | — | `204 No Content` | — |

`depends_on` is a task ref. A new edge that would create a cycle ⇒ `422 dependency_cycle`. Adding a
dependency that already exists is **idempotent**: the call still returns `201`, but **no duplicate
`task.dependency_added` event** is emitted.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/dependencies" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: dep-add-001' -d '{"depends_on":"TASK-2"}'

curl -sS "$CONVENE_URL/api/v1/tasks/TASK-1/dependencies" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"

curl -sS -X DELETE "$CONVENE_URL/api/v1/tasks/TASK-1/dependencies/TASK-2" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```
