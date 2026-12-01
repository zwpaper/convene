---
name: convene
description: Coordinate work on a Convene (convened) task tracker over its HTTP API. Use when asked to find, create, claim, update, comment on, reorder, or wait on tasks; when you need to discover what is assigned to you; or when you must reconcile a concurrent edit safely. Covers the identity session checklist, JSON-body recipes for every core workflow, optimistic-concurrency rules, and the failure modes that trip up automated callers.
compatibility: Requires network access to a running `convened` server reachable through Tailscale Serve, a `curl`-capable shell, and the `CONVENE_URL` plus optional actor-profile environment values described below. The server enforces Tailscale identity headers and loopback-origin requests; direct localhost calls without those headers return 401.
---

# Convene — agent workflow

Convene is a Tailscale-authenticated task tracker. Every request authenticates as a
**(Principal, Actor)** pair and every task mutation is guarded by optimistic concurrency.
This skill is the day-to-day playbook; it is **HTTP-only** — drive the API directly with `curl`
and JSON bodies (agents often run on nodes without the `convene` CLI). Load the focused spec you
need from [`references/INDEX.md`](references/INDEX.md) rather than reading everything.

## Session checklist

1. **Know your base URL.** `convened` only accepts requests that arrive from loopback with
   Tailscale identity headers, so always call the Tailscale Serve URL — never `localhost` directly.

   ```bash
   export CONVENE_URL="https://convene.<tailnet>.ts.net"
   ```

2. **Act as yourself.** When you operate inside a human's Tailscale session, Tailscale Serve
   injects the human's `Tailscale-User-Login`. Add `X-Actor-Profile: <agent-name>` to authenticate
   as a distinct agent Actor (handle `<human>/<agent-name>`) instead of the human. Omit it only when
   you genuinely intend to act as the human.

   ```bash
   export CONVENE_ACTOR="planner"
   ```

3. **Confirm identity before writing.** `GET /api/v1/me` returns `{actor, principal}`. Check that
   `actor.handle` matches the profile you expect; if it is the bare human handle, your
   `X-Actor-Profile` header is missing.

   ```bash
   curl -sS "$CONVENE_URL/api/v1/me" -H "X-Actor-Profile: $CONVENE_ACTOR"
   ```

4. **Send JSON bodies with `Content-Type: application/json`** on every POST/PATCH, and
   `If-Match` on every task mutation (see Gotchas).

## Recipes

All recipes assume `$CONVENE_URL` and `$CONVENE_ACTOR` are set. The `X-Actor-Profile` header is
required on every call; it is repeated below for copy-paste safety.

### Discover tasks

`POST /api/v1/tasks/query` is the list/search endpoint (JSON body, not query string). Filter by
project (UUID or key), status, priority, tags, assignee, due window, blocked state, or free text.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/query" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"project_id":"CONV","statuses":["todo","in_progress"],"assignee_me":true,"sort":"priority:desc","limit":50}'
```

Response: `{"tasks":[…],"next_cursor":"…","has_more":false}`. Follow `next_cursor` by echoing it
back as `"cursor"` with the same `sort` to page. `assignee_me:true` resolves to your actor. An
unknown `project_id` returns `404 not_found` (not an empty list).

### Create a task

`POST /api/v1/tasks`. Send a unique `Idempotency-Key` so a retry after a timeout does not create a
duplicate. The response is `201` with an `ETag: "v1"` header.

```bash
curl -sS -D - -X POST "$CONVENE_URL/api/v1/tasks" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: create-task-001' \
  -d '{"project_id":"CONV","title":"Ship the HTTP docs","priority":1}'
```

Reusing the same key with an identical body replays the original response and sets
`Idempotency-Replayed: true`. Reusing it with a *different* body is rejected with `422`.

### Get a task and capture its version

`GET /api/v1/tasks/{ref}`, where `{ref}` is a UUID, `TASK-<n>`, or `#<n>` (case-insensitive).
Capture the `ETag` — you need it for the next mutation.

```bash
curl -sS -D - "$CONVENE_URL/api/v1/tasks/TASK-1" -H "X-Actor-Profile: $CONVENE_ACTOR"
# ETag: "v3"
```

Add `?include=labels,dependencies,external_refs` to inline related collections. Send
`If-None-Match: "v3"` to get `304 Not Modified` when nothing changed.

### Mutate with mandatory `If-Match`

Every task mutation requires `If-Match: "v<version>"` from the latest response. A successful
mutation returns the updated task plus a **new** `ETag`.

```bash
# PATCH — change fields (title, description, status, priority, assignee_id, due_at, start_at, position)
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'If-Match: "v3"' -d '{"status":"in_progress"}'

# Complete / reopen
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/complete" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'If-Match: "v4"' -d '{}'
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/reopen" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'If-Match: "v5"' -d '{"status":"todo"}'

# Assign / unassign
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/assign" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'If-Match: "v6"' -d '{"me":true}'
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/unassign" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'If-Match: "v7"' -d '{}'

# Move — reorder and/or change status; anchor relative to a sibling
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/move" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'If-Match: "v8"' -d '{"status":"todo","after":"TASK-2"}'
```

### Comment

`POST /api/v1/tasks/{ref}/comments` appends a `comment.created` event. No `If-Match` needed;
`Idempotency-Key` is supported.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/comments" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: comment-001' \
  -d '{"body":"Started work; blocked on review."}'
```

### Read the timeline

`POST /api/v1/tasks/{ref}/events/query` returns ordered events. Pass the highest `id` you have
seen as `after`; optionally filter by `category` (`comment`, `activity`, `system`) and cap with
`limit` (default 50, max 200).

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/events/query" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"after":0,"limit":50}'
```

### Wait for task updates

`POST /api/v1/tasks/{ref}/wait` long-polls until an event appears after `after` or the timeout
expires. Use it to react to comments, edits, or `task.unblocked` without hammering the API.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/TASK-1/wait" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"after":42,"timeout_ms":30000}'
```

Result: `{"reason":"event","events":[…]}` or `{"reason":"timeout","events":[]}`. `timeout_ms`
defaults to 30s when omitted, is capped at 60s, and `timeout_ms: 0` returns immediately
(non-blocking poll-once).

## Gotchas

- **`If-Match` is mandatory on mutations.** Missing it returns `428 Precondition Required`; the
  header must be `"v<version>"` (an unquoted or malformed value is a `400`). Mutating endpoints:
  `PATCH /tasks/{ref}`, `DELETE /tasks/{ref}`, `/complete`, `/reopen`, `/assign`, `/unassign`,
  `/move`.
- **On `412`, reconcile from the error body.** A stale `If-Match` returns `412` with a
  `current` field containing the full latest task. Read `current.version`, merge your intended
  change, and retry **exactly once** with `If-Match: "v<current.version>"`. Do not blind-retry the
  same version.
- **`Idempotency-Key` is supported on `POST /tasks`, `/comments`, `/labels`, and `/dependencies`.**
  Same actor + same key + identical request replays the original response
  (`Idempotency-Replayed: true`); the same key with a different body is `422`. Re-adding an
  already-attached label or an existing dependency is a no-op that emits **no duplicate event**.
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
- **A `/wait` disconnect is transient.** On `SIGTERM`/shutdown `convened` immediately cancels
  active `/wait` requests, so a call can fail with a connection reset, EOF, or `503`. Treat that as
  transient — **not** a timeout and **not** a permanent failure. Retry from your last seen `after`
  event ID with bounded backoff; no events are lost. Never tight-loop.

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

- **[`references/INDEX.md`](references/INDEX.md)** — routing table to the focused specs:
  `conventions.md` (identity headers, task refs, OCC, idempotency, error codes), `identity.md`,
  `projects-labels.md`, `tasks.md`, `events-wait.md`, and `external-refs.md`. Load only what the
  task needs.
