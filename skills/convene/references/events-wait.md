# Convene — comments, events & wait

## Event object

```json
{"id": 42, "type": "comment.created", "entity_type": "task", "entity_id": "018f…",
 "task_id": "018f…", "actor_id": "…", "actor": { …ActorSummary… }, "category": "comment",
 "payload": "{\"body\":\"…\"}", "created_at": 1700000000000,
 "parent_event_id": null, "edited_at": null, "deleted_at": null}
```

`payload` is a JSON **string**. `category` ∈ `comment | activity | system`. `actor` is the inline
`ActorSummary` (`{id, principal_id, kind, handle, display_name, profile, via, avatar_url}`; `kind`
is `"human"`, while `profile` and `via` are `null` under 1D identity). `parent_event_id` links a threaded reply to its parent
comment; `edited_at` is stamped when a comment is edited; `deleted_at` is set when a comment is
soft-deleted (its body is redacted to `{"body":"","deleted":true}`).

Event `type`s: `task.created`, `task.updated`, `task.status_changed`, `task.assigned`,
`task.parent_changed`, `task.moved`, `task.deleted`, `task.restored`, `task.labels_added`,
`task.label_removed`, `task.dependency_added`, `task.dependency_removed`, `task.unblocked`,
`task.external_ref_upserted`, `task.external_ref_deleted`, `comment.created`, `comment.updated`,
and `comment.deleted`.

## Comments

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/comments` | `{body, parent_event_id?}` | `201 Event` (`comment.created`) |
| `PATCH /api/v1/tasks/{ref}/comments/{event_id}` | `{body}` | `200 Event` (stamps `edited_at`) |
| `DELETE /api/v1/tasks/{ref}/comments/{event_id}` | — | `204 No Content` (soft delete) |

- `body` is required and non-empty. `actor_id` in the body is ignored.
- `parent_event_id` threads a **reply** onto an existing comment on the same task; a parent that is
  missing, belongs to another task, is not a `comment`, or is deleted ⇒ `404`/`409`/`400`.
- `PATCH`/`DELETE` identify the comment by its event `id`; no `If-Match`. A non-comment event ⇒
  `409 conflict`; editing/deleting an already-deleted comment ⇒ `409 conflict`.
- `Idempotency-Key` is supported on **create**: a replay returns `201` with
  `Idempotency-Replayed: true` and the original `comment.created` event.

```bash
# Create
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/comments" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: comment-001' \
  -d '{"body":"Started work; blocked on review."}'

# Threaded reply
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/comments" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"body":"Thanks — picking this up.","parent_event_id":42}'

# Edit / delete
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1/comments/42" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"body":"Updated note."}'
curl -sS -X DELETE "$CONVENE_URL/api/v1/tasks/TASK-1/comments/42" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

## Event timeline

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/events/query` | `{after?, category?, limit?}` | `200 {events:[Event…]}` |

- `after` is the exclusive event-ID lower bound (default `0`; negative ⇒ `400`).
- `category` ∈ `comment | activity | system`.
- `limit` default 50, max 200.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/events/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"after":0,"limit":50}'
```

## `task.unblocked`

When a task's **last** blocking dependency reaches a terminal state, is soft-deleted, or the
dependency edge is removed, the server appends a `task.unblocked` event to each newly unblocked
**dependent** task (activity category) and wakes any `/wait` subscriber on it:

```json
{"unblocked_by_task_id": "018f…", "unblocked_by_number": 2}
```

A dependent that is itself terminal (`done`/`cancelled`) does not receive the event.

## Long-poll wait

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/wait` | `{after?, timeout_ms?}` | `200 {reason, events}` |

- `after` is the exclusive event-ID lower bound (default `0`; negative ⇒ `400`).
- `timeout_ms`:
  - **omitted** ⇒ default 30000 ms (30s),
  - **`0`** ⇒ non-blocking **poll-once**: returns immediately with any events already after `after`,
    otherwise `{"reason":"timeout","events":[]}`,
  - positive ⇒ blocks up to that many ms, capped at 60000 ms,
  - negative ⇒ `400 validation_error`.
- Result: `{"reason":"event","events":[…]}`, `{"reason":"timeout","events":[]}` on expiry
  (still `200`), or `503 shutting_down` if the server is shutting down (see below).

```bash
# Block up to 30s (default) for anything after event 42.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"after":42}'

# Non-blocking poll-once.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"after":42,"timeout_ms":0}'
```

### Retrying `/wait` across a server restart or shutdown

The server cancels active `/wait` requests as soon as it receives `SIGTERM`/`SIGINT`, so a call can
end in one of two ways:

1. A **`503`** problem response with `code: "shutting_down"` and a `Retry-After: 2` header:

   ```json
   {"type": "https://convene.invalid/problems/shutting_down", "title": "Service Unavailable",
    "status": 503, "detail": "server is shutting down", "code": "shutting_down",
    "hint": "Server is shutting down; retry POST /api/v1/tasks/{ref}/wait from your last seen after event ID with backoff."}
   ```

2. A **bare transport disconnect** — the connection closes without a JSON body, surfacing as a
   connection reset or `EOF`.

Treat **both** as **transient** (the same as each other):

- Do **not** assume it was a timeout, and do **not** give up permanently.
- Re-issue `/wait` from your **last seen `after` event ID** (e.g. the task's `last_event_id`) — no
  events are lost; any write that landed before shutdown is already persisted and will be returned
  by the next call.
- Honor `Retry-After` when present and apply **bounded exponential backoff** between retries
  (e.g. 0.5s → 1s → 2s, capped). Never tight-loop.
- If retries keep failing, fall back to `POST /api/v1/tasks/{ref}/events/query` for a bounded poll.
