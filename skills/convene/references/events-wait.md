# Convene — comments, events & wait

## Event object

```json
{"id": 42, "type": "comment.created", "entity_type": "task", "entity_id": "018f…",
 "task_id": "018f…", "actor_id": "…", "category": "comment",
 "payload": "{\"body\":\"…\"}", "created_at": 1700000000000}
```

`payload` is a JSON **string**. `category` ∈ `comment | activity | system`.

Event `type`s: `task.created`, `task.updated`, `task.status_changed`, `task.assigned`,
`task.moved`, `task.deleted`, `task.labels_added`, `task.label_removed`, `task.dependency_added`,
`task.dependency_removed`, `task.unblocked`, `task.external_ref_upserted`, and `comment.created`.

## Comments

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/tasks/{ref}/comments` | `{body}` | `201 Event` (`comment.created`) |

- `body` is required and non-empty. `actor_id` in the body is ignored.
- `Idempotency-Key` is supported: a replay returns `201` with `Idempotency-Replayed: true` and the
  original `comment.created` event.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/comments" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: comment-001' \
  -d '{"body":"Started work; blocked on review."}'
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
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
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
- Result: `{"reason":"event","events":[…]}` when an event arrives (including `task.unblocked`), or
  `{"reason":"timeout","events":[]}` on expiry (still `200`).

```bash
# Block up to 30s (default) for anything after event 42.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"after":42}'

# Non-blocking poll-once.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"after":42,"timeout_ms":0}'
```

### Retrying `/wait` across a server restart or shutdown

`convened` cancels active `/wait` requests as soon as it receives `SIGTERM`/`SIGINT` (the signal
context is the base context for every connection), so the connection closes without a JSON body —
clients observe a **connection reset, EOF, or `503`**. Treat this as **transient**:

- Do **not** assume it was a timeout, and do **not** give up permanently.
- Re-issue `/wait` from your **last seen `after` event ID** — no events are lost; any write that
  landed before shutdown is already persisted and will be returned by the next call.
- Apply **bounded exponential backoff** between retries (e.g. 0.5s → 1s → 2s, capped). Never
  tight-loop.
- If retries keep failing, fall back to `POST /api/v1/tasks/{ref}/events/query` for a bounded poll.
