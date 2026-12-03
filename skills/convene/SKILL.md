---
name: convene
description: Coordinate work on a Convene task tracker, either over its HTTP API or with the local convene CLI. Use when asked to find, create, claim, update, comment on, reorder, or wait on tasks; when you need to discover what is assigned to you; or when you must reconcile a concurrent edit safely. Covers the identity session checklist, JSON-body recipes for every core workflow, optimistic-concurrency rules, and the failure modes that trip up automated callers.
compatibility: HTTP usage needs network access to a running `convene serve` server, a `curl`-capable shell, and the `CONVENE_URL` plus optional actor environment values described below. On the same machine you can instead drive the local SQLite database directly with the `convene` CLI, with no server required.
---

# Convene — agent workflow

Convene is a local-first task tracker. Every request resolves to a **(Principal, Actor)** pair and
every task mutation is guarded by optimistic concurrency. This skill is the day-to-day playbook. It
works **over HTTP** (drive a running `convene serve` with `curl` and JSON bodies) or, on the same
machine, **directly with the `convene` CLI**. Load the focused spec you need from
[`references/INDEX.md`](references/INDEX.md).

## Session checklist

1. **Pick your transport.**
   - **Remote / shared** — call a running `convene serve` over HTTP. The server has no
     authentication, so use the URL you were given: `export CONVENE_URL="http://127.0.0.1:8080"`.
   - **Same machine** — use the `convene` CLI against the local database; no server or URL is
     needed, and `--json` gives machine-readable output (e.g. `convene task list --project CONV`).

2. **Act as yourself.** Identity is local-first 1D user identity (`kind: "human"`,
   `source: "local"`, `profile: null`):
   - **Over HTTP:** pass optional `X-Actor-Email` (fallback `X-Actor`) and `X-Actor-Name` headers
     (e.g. `export CONVENE_ACTOR_EMAIL="planner@agent.local"` and
     `export CONVENE_ACTOR_NAME="Planner"`). If omitted, the server falls back to `GIT_AUTHOR_*` /
     `GIT_COMMITTER_*` env vars, then the OS user.
   - **Direct CLI:** set `GIT_AUTHOR_EMAIL` / `GIT_AUTHOR_NAME` (or `GIT_COMMITTER_EMAIL` /
     `GIT_COMMITTER_NAME`), falling back to the OS user.

3. **Confirm identity before writing.** `GET /api/v1/me` (or `convene me`) returns
   `{actor, principal}`. Check that `actor.handle` / `actor.display_name` match the identity you
   expect.

   ```bash
   curl -sS "$CONVENE_URL/api/v1/me" \
     -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
   ```

4. **Send JSON bodies with `Content-Type: application/json`** on every POST/PATCH, and
   `If-Match` on every task mutation (see Gotchas).

## Recipes

All recipes assume `$CONVENE_URL`, `$CONVENE_ACTOR_EMAIL`, and `$CONVENE_ACTOR_NAME` are set;
`X-Actor-Email` and `X-Actor-Name` are repeated on every call (or omit both to use the server's
default Git/OS user).

### Discover tasks

`POST /api/v1/tasks/query` is the list/search endpoint (JSON body, not query string). Filter by
project (UUID or key), status, priority, tags, assignee, due window, blocked/ready/deferred state,
parent (`parent_task_id` or `top_level_only`), or free text.

**Default visibility.** A query hides `done`/`cancelled` tasks (pass `"include_closed":true`, or an
explicit `"statuses":[…]`, to include them) **and** hides future-deferred tasks whose `start_at` is
after now (pass `"include_deferred":true`, or `"deferred":true|false` to control it). Soft-deleted
tasks stay hidden unless `"include_deleted":true`. `"tz":"Europe/Berlin"` sets the IANA timezone
for the `due: today|week|month|overdue` windows (storage stays UTC epoch-ms).

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"project_id":"CONV","statuses":["todo","in_progress"],"assignee_me":true,"ready":true,"tz":"Europe/Berlin","include":["subtasks"],"sort":"priority:desc","limit":50}'
```

Response: `{"tasks":[…],"next_cursor":"…","has_more":false}`. Each task is enriched with inline
`created_by_actor`/`updated_by_actor`/`assignee_actor` summaries and a `last_event_id`. Follow
`next_cursor` by echoing it back as `"cursor"` with the same `sort` to page. `assignee_me:true`
resolves to your actor. An unknown `project_id` returns `404 not_found` (not an empty list).

### Create a task

`POST /api/v1/tasks`. Send a unique `Idempotency-Key` so a retry after a timeout does not create a
duplicate. The response is `201` with an `ETag: "v1"` header.

```bash
curl -sS -D - -X POST "$CONVENE_URL/api/v1/tasks" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: create-task-001' \
  -d '{"project_id":"CONV","title":"Ship the HTTP docs","priority":1}'
```

Reusing the same key with an identical body replays the original response and sets
`Idempotency-Replayed: true`. Reusing it with a *different* body is rejected with `422`.

### Get a task and capture its version

`GET /api/v1/tasks/{ref}`, where `{ref}` is a UUID, `TASK-<n>`, or `#<n>` (case-insensitive).
Capture the `ETag` — you need it for the next mutation — and the `last_event_id` — use it as the
`after` cursor for `/wait` and `/events/query` with no extra round-trip.

```bash
curl -sS -D - "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
# ETag: "v3"  (body also carries "last_event_id": 42)
```

Add `?include=labels,dependencies,external_refs,subtasks` to inline related collections. Send
`If-None-Match: "v3"` to get `304 Not Modified` when nothing changed.

### Mutate with mandatory `If-Match`

Every task mutation requires `If-Match: "v<version>"` from the latest response. A successful
mutation returns the updated task plus a **new** `ETag`.

```bash
# PATCH — change fields (parent_task_id, title, description, status, priority, assignee_id, due_at, start_at, position)
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'If-Match: "v3"' -d '{"status":"in_progress"}'

# Complete / reopen
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/complete" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'If-Match: "v4"' -d '{}'
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/reopen" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"status":"todo"}' -H 'If-Match: "v5"'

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
```

### Comment

`POST /api/v1/tasks/{ref}/comments` appends a `comment.created` event. No `If-Match` needed;
`Idempotency-Key` is supported. Pass `"parent_event_id":<id>` to thread a reply onto an existing
comment.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/comments" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: comment-001' \
  -d '{"body":"Started work; blocked on review."}'
```

Edit or delete a comment by its event `id` (`PATCH`/`DELETE …/comments/{event_id}`; no `If-Match`).
Editing stamps `edited_at`; deleting soft-deletes the event, redacts its body, and leaves a
`comment.deleted` activity marker in the timeline.

```bash
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1/comments/42" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"body":"Updated note."}'
curl -sS -X DELETE "$CONVENE_URL/api/v1/tasks/TASK-1/comments/42" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

### Read the timeline

`POST /api/v1/tasks/{ref}/events/query` returns ordered events, each with an inline `actor` summary
and `parent_event_id`/`edited_at`/`deleted_at`. Pass the highest `id` you have seen as `after`;
filter by `category` (`comment`/`activity`/`system`) and cap with `limit` (default 50, max 200).

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/events/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"after":0,"limit":50}'
```

### Wait for task updates

`POST /api/v1/tasks/{ref}/wait` long-polls until an event appears after `after` or the timeout
expires. Use it to react to comments, edits, or `task.unblocked` without hammering the API.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"after":42,"timeout_ms":30000}'
```

Result: `{"reason":"event","events":[…]}` or `{"reason":"timeout","events":[]}`. `timeout_ms`
defaults to 30s when omitted, is capped at 60s, and `timeout_ms: 0` returns immediately
(non-blocking poll-once).

**`503 shutting_down` is transient.** When the server shuts down it cancels in-flight `/wait` calls,
which surface as `503` with `code: "shutting_down"` and a `Retry-After: 2` header — or as a bare
transport disconnect/EOF. Treat both the same: **not** a timeout and **not** a permanent failure.
Re-issue `/wait` from your last seen `after` event ID (the task's `last_event_id`) with bounded
backoff; no events are lost.

### Subtasks, bulk & lifecycle

- **Subtasks** — set `parent_task_id` on create/PATCH (a task ref; `null` detaches), filter with
  `parent_task_id`/`top_level_only`, and inline children with `include=subtasks` (a cycle ⇒
  `422 hierarchy_cycle`).
- **Bulk** — `POST /api/v1/tasks/bulk/{create,patch,complete}` each take up to 100 items and return
  `{"results":[{index, ok, status, task?, error?}]}`; one failure never aborts the rest.
- **Lifecycle** — restore a soft-deleted task with `POST /tasks/{ref}/restore` (`If-Match`);
  `DELETE /projects/{id}`; `PATCH`/`DELETE /labels/{id}`; `POST /external-refs/query` and
  `DELETE /external-refs`.

## Gotchas

- **`If-Match` is mandatory on mutations.** Missing it returns `428 Precondition Required`; the
  header must be `"v<version>"` (an unquoted or malformed value is a `400`). Mutating endpoints:
  `PATCH /tasks/{ref}`, `DELETE /tasks/{ref}`, `/restore`, `/complete`, `/reopen`, `/assign`,
  `/unassign`, `/move`.
- **On `412`, reconcile from the error body.** A stale `If-Match` returns `412` with a
  `current` field containing the full latest task. Read `current.version`, merge your intended
  change, and retry **exactly once** with `If-Match: "v<current.version>"`. Do not blind-retry the
  same version.
- **`Idempotency-Key` is supported on `POST /tasks`, `/tasks/bulk/create`, `/comments`, `/labels`,
  and `/dependencies`.** Same actor + key + identical request replays the original response
  (`Idempotency-Replayed: true`); a different body is `422`. Re-adding an attached label or an
  existing dependency is a no-op with **no duplicate event**.
- **`blocked` is derived, not a status.** A task is *blocked* when it depends on another task that
  is not `done`/`cancelled`. You see it as the read-only boolean `is_blocked` and can filter with
  `"blocked":true|false`; you never set it.
- **`task.unblocked` wakes `/wait`.** When a task's last blocker is completed, cancelled,
  soft-deleted, or has its dependency removed, the server appends `task.unblocked` to each newly
  unblocked dependent task and wakes any `/wait` subscriber on it — no polling required.
- **Unknown `project_id` in `POST /api/v1/tasks/query` is a `404`.** A UUID or key that does not
  resolve returns `404 not_found`, not an empty task list.
- **`status` is a 5-value enum:** `backlog`, `todo`, `in_progress`, `done`, `cancelled`. Omit it on
  create to get `todo`. Any other value is a `400`.
- **Attribution fields in the body are ignored.** `created_by`, `updated_by`, and `actor_id` sent
  in a JSON body are silently dropped; the server always uses your authenticated Actor. There is no
  way to write as someone else.
- **`/wait` timeouts are not errors.** A timeout returns `200 {"reason":"timeout","events":[]}`. Do
  **not** tight-loop retry — re-issue `/wait` with the same `after` and a sensible timeout, or
  fall back to `/events/query` for a bounded poll.
- **A `/wait` disconnect or `503 shutting_down` is transient.** On shutdown the server cancels
  active `/wait` calls, yielding `503 code:"shutting_down"` (`Retry-After: 2`), a connection reset,
  or `EOF`. Retry from your last seen `after` with bounded backoff; never tight-loop — no events lost.

## Validation loop

After every write, close the loop before moving on:

1. **Write** — issue the mutation with the current `If-Match`.
2. **Read back** — `GET /api/v1/tasks/{ref}` (or `/events/query`) and confirm the field you changed
   is what you intended and the `ETag` advanced.
3. **Verify** — check the invariant, not just the HTTP status: `status`/`completed_at` moved
   together, the assignee is the actor you asked for, the comment appears in the timeline, the
   dependency edge exists. If it does not hold, reconcile (re-read, merge, retry once) rather than
   stacking another mutation on an uncertain state.

## Reference

Load only the focused spec you need from **[`references/INDEX.md`](references/INDEX.md)**: identity
headers/task refs/OCC/idempotency/errors (`conventions.md`), plus `identity.md`,
`projects-labels.md`, `tasks.md`, `events-wait.md`, and `external-refs.md`.
