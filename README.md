# Convene

Convene (`convened`) is a single-node, Tailscale-authenticated task tracker with an HTTP API
built for both humans and agents. It pairs a small, predictable REST surface with the
primitives autonomous callers actually need: **mandatory optimistic concurrency** on every
mutation, **idempotent** task creation, **dual task references** (`TASK-<n>` or UUID), a
JSON-body **query** endpoint, and a **long-poll change feed** (`/wait`) for reacting to updates.

## Positioning

- **Agent-first API.** JSON bodies everywhere, no hidden form state, stable error codes.
- **Safe concurrent writers.** Every mutation requires `If-Match: "v<version>"`; a stale write
  returns `412` with the full `current` task so the caller can reconcile in one round trip.
- **Identity you can reason about.** A request authenticates as a 2D *(Principal, Actor)* pair:
  a human Principal (from the Tailscale session) plus an Actor that may be a named agent
  profile. No ambient "capabilities" — the actor *is* the authorization boundary.
- **Local-first storage.** A single SQLite database in WAL mode; no external services.

## Non-goals

- **No web UI.** Convene is an API; clients bring their own front end.
- **No non-Tailscale auth in v1.** `convened` refuses to start without `--tailscale`, and every
  `/api/v1/` request must arrive through a loopback Tailscale proxy. Other identity modes are TBD.
- **No clustering or shared database.** One process, one SQLite file; scaling is out of scope.
- **No notifications, webhooks, or email.** Callers poll or long-poll `/wait`.
- **No fine-grained RBAC.** There is deliberately no `can` field; permissions belong to a future
  track. v1 assumes a trusted tailnet.
- **No real-time push transport.** `/wait` is long-polling, not WebSockets/SSE.

## Build

```bash
CGO_ENABLED=0 go build ./cmd/convened
```

Requires Go 1.26+. The pure-Go SQLite driver (`modernc.org/sqlite`) keeps `CGO_ENABLED=0`
builds working.

## Run

```bash
./convened \
  --tailscale \
  --listen 127.0.0.1:8080 \
  --db ./convene.db
```

Flags:

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `127.0.0.1:8080` | HTTP listen address (keep it on loopback). |
| `--db` | `./convene.db` | SQLite database file path. |
| `--tailscale` | `false` | **Required in v1.** Enables Tailscale identity header mode. |
| `--tailscale-host` | `""` | Optional expected `Host` header; set to pin the Serve hostname. |

### Expose it with Tailscale Serve

`convened` only trusts requests that originate from loopback and carry Tailscale identity
headers, so front it with [Tailscale Serve](https://tailscale.com/kb/1312/serve) rather than
exposing the port directly. Serve terminates TLS, proxies to `127.0.0.1:8080`, and injects the
`Tailscale-User-*` identity headers:

```bash
tailscale serve --bg 8080
# -> https://<host>.<tailnet>.ts.net now proxies to http://127.0.0.1:8080
```

If Serve assigns a stable hostname, start `convened` with `--tailscale-host <host>.<tailnet>.ts.net`
so requests with an unexpected `Host` are rejected.

## Quick walkthrough

An agent acting on behalf of a human adds `X-Actor-Profile` so it authenticates as its own Actor
rather than as the human. Tailscale Serve supplies the human's `Tailscale-User-Login`.

```bash
export CONVENE_URL="https://convene.<tailnet>.ts.net"
export CONVENE_ACTOR="planner"

# Who am I?
curl -sS "$CONVENE_URL/api/v1/me" -H "X-Actor-Profile: $CONVENE_ACTOR"

# Create a project.
curl -sS -X POST "$CONVENE_URL/api/v1/projects" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"key":"CONV","name":"Convene"}'

# Create a task (idempotent), capturing the ETag.
curl -sS -D - -X POST "$CONVENE_URL/api/v1/tasks" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: create-task-001' \
  -d '{"project_id":"CONV","title":"Ship the HTTP docs","priority":1}'
# -> 201 Created, ETag: "v1"

# Read it back and capture its version.
curl -sS -D - "$CONVENE_URL/api/v1/tasks/TASK-1" -H "X-Actor-Profile: $CONVENE_ACTOR"

# Mutate with mandatory If-Match.
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -H 'If-Match: "v1"' -d '{"status":"in_progress"}'

# Discover work assigned to this actor.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/query" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"assignee_me":true,"statuses":["todo","in_progress"]}'
```

The complete endpoint reference, OCC rules, and error codes live in
[`skills/convene/references/HTTP.md`](skills/convene/references/HTTP.md). For an agent-oriented
workflow (session checklist, recipes, gotchas), read
[`skills/convene/SKILL.md`](skills/convene/SKILL.md).

## Architecture

```
cmd/convened/          Entrypoint: flags, store + service wiring, graceful shutdown
internal/identity/      Tailscale header auth -> (Principal, Actor) resolution middleware
internal/httpapi/       Routes, JSON encode/decode, RFC 9457 problems, OCC + idempotency
internal/service/       Domain logic: tasks, projects, labels, deps, events, wait
internal/store/         SQLite store (WAL), goose migrations, sqlc-generated queries
internal/broker/        In-process per-task wakeups backing long-poll /wait
sqlc.yaml               sqlc config (schema: migrations, queries: store/queries)
```

Data flows one way: `httpapi` decodes and validates transport concerns, `service` enforces
domain rules and emits events inside write transactions, and `store` owns persistence. The
`broker` is a process-local pub/sub used only to wake `/wait` subscribers on a task write.
