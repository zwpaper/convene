# Convene

Convene (`convened`) is a single-node, Tailscale-authenticated task tracker with an HTTP API
built for both humans and agents. It pairs a small, predictable REST surface with the
primitives autonomous callers actually need: **mandatory optimistic concurrency** on every
mutation, **idempotent** task creation, **dual task references** (`TASK-<n>` or UUID), a
JSON-body **query** endpoint, and a **long-poll change feed** (`/wait`) for reacting to updates.

v1.2 fills out the task lifecycle: inline **actor enrichment** on tasks and events (`via` links an
agent actor to the principal it acts for), **subtasks** via `parent_task_id`, **threaded and
editable comments** (reply/edit/soft-delete), **bulk** create/patch/complete endpoints, and
richer queries (**`start_at`** deferral, IANA **`tz`** for `due: today|week|month|overdue`
windows, plus `ready`/`parent_task_id`/`top_level_only`).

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

Build the single-binary server (with the Web UI embedded into `convened`) and CLI:

```bash
make build
```

This runs `bun install --frozen-lockfile && bun run build:embed` in `web/` (emitting static assets
into `internal/webui/dist`), then builds pure-Go (`CGO_ENABLED=0`) `convened` and `convene`
binaries.

To build only the Go binaries without rebuilding `web/` (for API-only development or fresh
checkouts without Bun):

```bash
make build-no-ui
# or directly:
CGO_ENABLED=0 go build ./cmd/convened ./cmd/convene
```

Requires Go 1.26+. The pure-Go SQLite driver (`modernc.org/sqlite`) keeps `CGO_ENABLED=0` builds
working.

## Web UI (`web/`)

A Vite + React client lives in [`web/`](web/) and is embedded into `convened` when built via
`make build` (or `cd web && bun run build:embed`). It is served on the same port as `/api/` in
both `--tsnet` and `--tailscale` modes (disable with `--no-ui`), and protected on mutating API
requests by a same-origin `Sec-Fetch-Site` CSRF guard.

For local UI iteration without rebuilding the Go binary, run Vite in dev mode with [Bun](https://bun.sh/)
and a running `convened` server:

```bash
cd web
bun install
CONVENE_DEV_TAILSCALE_LOGIN=ada@example.com bun run dev   # Vite dev server on :5173
```

The dev server proxies `/api` and `/healthz` to `CONVENE_API_URL` (default
`http://127.0.0.1:8080`) and injects `CONVENE_DEV_TAILSCALE_LOGIN` as the
`Tailscale-User-Login` header, so you can iterate without Tailscale Serve.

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
| `--listen` | `127.0.0.1:8080` | HTTP listen address in `--tailscale` mode (keep it on loopback). |
| `--db` | `./convene.db` | SQLite database file path. |
| `--tailscale` | `false` | Enable Tailscale Serve identity header mode (mutually exclusive with `--tsnet`). |
| `--tailscale-host` | `""` | Optional expected `Host` header in `--tailscale` mode; set to pin the Serve hostname. |
| `--tsnet` | `false` | Register `convened` directly as an embedded Tailscale node (mutually exclusive with `--tailscale`). |
| `--tsnet-hostname` | `"convene"` | Hostname of this node on the tailnet (`--tsnet` mode). |
| `--tsnet-dir` | `""` | Persistent state directory for `tsnet` (empty uses `tsnet` default). |
| `--tsnet-control-url` | `$TS_CONTROL_URL` | Custom control plane URL (e.g. Headscale). |
| `--tsnet-auth-key` | `$TS_AUTHKEY` | Optional Tailscale/Headscale auth key. |
| `--tsnet-https` | `true` | Serve HTTPS on `:443` (with `:80` redirect) when tailnet HTTPS certs are available. |
| `--tsnet-port` | `80` | HTTP port in `--tsnet` mode when HTTPS is disabled or unavailable. |
| `--tsnet-ephemeral` | `false` | Register as an ephemeral tailnet node. |
| `--tsnet-verbose` | `false` | Enable verbose `tsnet` logging. |
| `--no-ui` | `false` | Disable serving the embedded Web UI even when assets are embedded. |
| `--idempotency-ttl` | `168h` (7 days) | Retention TTL for stored idempotency keys; `0` disables pruning. |

### Back up the database

`convened db backup` writes a consistent SQLite snapshot without stopping the server:

```bash
./convened db backup --db ./convene.db --out ./convene-backup.db
```

| Flag | Default | Purpose |
| --- | --- | --- |
| `--db` | `./convene.db` | Source SQLite database file path (required). |
| `--out` | `""` | Destination backup SQLite file path (required). |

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

### Running as an Embedded Tailscale Node (`--tsnet`)

Instead of running a separate `tailscaled` + `tailscale serve` proxy, `convened` can join your
tailnet directly as an embedded `tsnet` node and authenticate peers via `WhoIs` over WireGuard
(ignoring any spoofed `Tailscale-User-*` HTTP headers, while still honoring `X-Actor-Profile` for
2D agent identities):

**Tailscale SaaS (automatic HTTPS on `:443` + `:80` -> `https://` redirect when tailnet HTTPS is enabled):**

```bash
./convened \
  --tsnet \
  --tsnet-hostname convene \
  --tsnet-dir ./tsnet-state \
  --db ./convene.db
# On first start without --tsnet-auth-key, open the printed Tailscale login URL.
# Reachable at https://convene.<tailnet>.ts.net
```

**Headscale / custom control plane (HTTP or TLS depending on server capabilities):**

```bash
./convened \
  --tsnet \
  --tsnet-hostname convene \
  --tsnet-dir ./convene-tsnet \
  --tsnet-control-url https://hs.ikw.app \
  --tsnet-auth-key "$TS_AUTHKEY" \
  --tsnet-https=false \
  --tsnet-port 80 \
  --db ./convene.db
# Open http://convene.tail.ikw.app/ directly in your browser (or https://convene.<tailnet>.ts.net/ on Tailscale SaaS)
```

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

## CLI (`convene`)

`convene` is a thin, pure-stdlib client over the same HTTP API. It is intended for **local testing
and human ergonomics** — agents driving the API across nodes should call the HTTP surface directly
with `curl` (see [`skills/convene/SKILL.md`](skills/convene/SKILL.md)).

```bash
# Global flags (also read from CONVENE_URL, CONVENE_PROFILE, CONVENE_TAILSCALE_LOGIN)
./convene --url https://convene.<tailnet>.ts.net --profile planner me
./convene task query --project CONV --assignee-me --output json
./convene task wait TASK-1 --after 42 --timeout-ms 30000
```

| Flag | Purpose |
| --- | --- |
| `--url` | Server base URL (env `CONVENE_URL`, default `http://127.0.0.1:8080`). |
| `--profile`, `--as` | Actor profile sent as `X-Actor-Profile` (env `CONVENE_PROFILE`). |
| `--tailscale-login` | `Tailscale-User-Login` header (env `CONVENE_TAILSCALE_LOGIN`). |
| `--tailscale-name` | `Tailscale-User-Name` header (env `CONVENE_TAILSCALE_NAME`). |
| `--request` | Pretty-print the outgoing HTTP request (headers + JSON body) to stderr. |
| `--output` | Output format: `text` (default) or `json` (pretty-printed JSON response). |

Commands: `health`, `me`, `actors`, `project` (`create|list|get|update|delete`), `label`
(`create|list|update|delete`),
`task` (`create|query|get|patch|complete|reopen|assign|unassign|move|delete|restore|bulk-complete|comment|comment-edit|comment-delete|events|wait|label-add|label-rm|dep-add|dep-rm`),
and `ref` (`upsert|lookup|list|delete`). For task mutations, `--if-match` is optional: when omitted
the CLI fetches the current `ETag` first.

The complete endpoint reference, OCC rules, and error codes are split by domain under
[`skills/convene/references/`](skills/convene/references/INDEX.md), starting at
[`INDEX.md`](skills/convene/references/INDEX.md). For an agent-oriented workflow (session checklist,
recipes, gotchas), read [`skills/convene/SKILL.md`](skills/convene/SKILL.md).

## Architecture

```
cmd/convened/           Server entrypoint: flags, store + service wiring, graceful shutdown
cmd/convene/            Optional CLI for local testing / human ergonomics
internal/client/        Thin stdlib HTTP client backing the convene CLI
internal/identity/      Tailscale header auth -> (Principal, Actor) resolution middleware
internal/httpapi/       Routes, JSON encode/decode, RFC 9457 problems, OCC + idempotency
internal/service/       Domain logic: tasks, projects, labels, deps, events, wait
internal/store/         SQLite store (WAL), goose migrations, sqlc-generated queries
internal/broker/        In-process per-task wakeups backing long-poll /wait
skills/convene/         Agent skill: SKILL.md + references/INDEX.md and per-domain specs
sqlc.yaml               sqlc config (schema: migrations, queries: store/queries)
```

Data flows one way: `httpapi` decodes and validates transport concerns, `service` enforces
domain rules and emits events inside write transactions, and `store` owns persistence. The
`broker` is a process-local pub/sub used only to wake `/wait` subscribers on a task write.
