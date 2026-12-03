# Convene

Convene is a single-binary, local-first task tracker for humans and agents. One `convene`
binary gives you a complete **CLI** for working directly against a local SQLite database, and
a **HTTP API + embedded Web UI** for shared or remote use — no daemon required for either.

It pairs a small, predictable REST surface with the primitives autonomous callers need:
**mandatory optimistic concurrency** on every mutation, **idempotent** task creation, **dual task
references** (`TASK-<n>` or UUID), a JSON-body **query** endpoint, and a **long-poll change feed**
(`/wait`) for reacting to updates. The task lifecycle includes inline **actor enrichment**
(`created_by_actor`, `updated_by_actor`, `assignee_actor`, and event `actor`), **subtasks** via `parent_task_id`, **threaded
and editable comments**, **bulk** create/patch/complete endpoints, and richer queries (`start_at`
deferral, IANA `tz` for `due: today|week|month|overdue` windows, plus `ready`/`parent_task_id`/
`top_level_only`).

## Positioning

- **CLI-first.** `convene init`, `convene board`, and the full `convene task …` surface run
  directly against the local SQLite file. No server, no network, no daemon.
- **HTTP + embedded Web UI second.** `convene serve` exposes the same operations over
  `/api/v1/*` and serves an embedded Apple-inspired Web UI on the same port.
- **Safe concurrent writers.** Every task mutation requires `If-Match: "v<version>"`; a stale write
  returns `412` with the full `current` task so the caller can reconcile in one round trip.
- **Simple local 1D identity.** Each caller resolves cleanly to a 1D *(Principal, Actor)*
  user identity from Git environment variables (`GIT_AUTHOR_NAME` / `GIT_AUTHOR_EMAIL`,
  `GIT_COMMITTER_NAME` / `GIT_COMMITTER_EMAIL`, falling back to the OS user) or optional HTTP
  `X-Actor-Email` / `X-Actor-Name` headers, so browser, CLI, and agent callers all work without an
  external identity provider.
- **Local-first storage.** A single SQLite database in WAL mode; no external services.

## Non-goals

- **No clustering or shared database.** One process, one SQLite file; scaling is out of scope.
- **No notifications, webhooks, or email.** Callers poll or long-poll `/wait`.
- **No fine-grained RBAC.** There is deliberately no `can` field; permissions belong to a future
  track. The server trusts its local operator.
- **No real-time push transport.** `/wait` is long-polling, not WebSockets/SSE.

## Build

Build the single `convene` binary with the Web UI embedded:

```bash
make build
```

This runs `bun install --frozen-lockfile && bun run build:embed` in `web/` (emitting static assets
into `internal/webui/dist`), then builds the pure-Go (`CGO_ENABLED=0`) `convene` binary.

To build only the Go binary without rebuilding `web/` (for API-only work, or a fresh checkout
without Bun), build without embedded UI assets:

```bash
make build-no-ui
# or directly:
CGO_ENABLED=0 go build -o convene ./cmd/convene
```

A binary built with `make build-no-ui` still runs everything; it simply has no Web UI to serve
(see `--no-ui` below for the runtime equivalent). Requires Go 1.26+. The pure-Go SQLite driver
(`modernc.org/sqlite`) keeps `CGO_ENABLED=0` builds working.

## CLI (`convene`)

`convene` operates directly on a SQLite database — there is no separate client/server split for
local use. It discovers the database in this order:

1. `--db` (or `CONVENE_DB`).
2. Walk up from `--cwd` (or `CONVENE_CWD`, else the current directory) looking for
   `.convene/convene.db`.
3. Fall back to `~/.convene/convene.db`.

### Global flags

| Flag | Env | Purpose |
| --- | --- | --- |
| `--db` | `CONVENE_DB` | SQLite database file path. |
| `--cwd` | `CONVENE_CWD` | Working directory for `.convene/convene.db` discovery. |
| `--json` | — | Shorthand for `--output json`. |
| `--output` | — | Output format: `text` (default) or `json`. |

For direct CLI commands, Convene resolves the caller's user identity automatically from Git
environment variables (`GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL` and
`GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME`), falling back to the OS user (`local` if unavailable).

### Commands

| Command | Purpose |
| --- | --- |
| `init` | Create `.convene/convene.db` in the working directory (optional `--project <key> [--name <name>]`). |
| `serve` | Start the HTTP API + embedded Web UI server (see below). |
| `board` | Render a terminal Kanban board (`--project`, `--include-closed`). |
| `db backup` | Write a consistent SQLite snapshot via `VACUUM INTO` (`--out <dest>`). |
| `me` | Show the active local actor and principal. |
| `actors` | List registered actors. |
| `project` | `create | list | get | update | delete`. |
| `label` | `create | list | update | delete`. |
| `task` | `<ref>` shorthand, `create | list | query | get | patch | edit | complete | reopen | assign | unassign | move | delete | restore | bulk-complete | comment | comment-edit | comment-delete | events | wait | label-add | label-rm | dep-add | dep-rm`. |
| `ref` | `upsert | lookup | list | delete`. |

`convene task 1` (or `TASK-1`, or a UUID) is shorthand for `convene task get <ref>`. `task list`
is an alias for `task query`, and `task edit` is an alias for `task patch`.

### Examples

```bash
# One-time setup in a project directory (creates ./.convene/convene.db).
convene init --project CONV --name Convene

# Create, list, and read tasks.
convene task create --project CONV --title "Ship the docs" --priority 1
convene task list --project CONV --assignee-me
convene task 1                 # shorthand for: convene task get 1

# Mutate and close the loop (version is fetched automatically when --if-match is omitted).
convene task complete 1
convene task comment 1 --body "Done."

# Machine-readable output for scripts.
convene --json task query --project CONV --status todo

# Consistent backup without stopping anything.
convene db backup --out ./convene-backup.db

# Kanban in the terminal.
convene board --project CONV
```

## HTTP server + embedded Web UI (`convene serve`)

`convene serve` runs the same operations over HTTP and serves the embedded Web UI on the same
port, backed by the same SQLite database.

```bash
convene serve --listen 127.0.0.1:8080 --db ./convene.db
# -> API at http://127.0.0.1:8080/api/v1/*
# -> Web UI at http://127.0.0.1:8080/
```

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `127.0.0.1:8080` | HTTP listen address. |
| `--no-ui` | `false` | Disable serving the embedded Web UI (API only). |
| `--idempotency-ttl` | `168h` (7 days) | Retention TTL for stored idempotency keys; `0` disables pruning. |

The global flags (`--db`, `--cwd`, `--json`, `--output`) apply here too. The server has no
authentication, so it logs a warning if `--listen` binds to a non-loopback address.

### Local 1D identity

Every `/api/v1/*` request resolves to a 1D user identity (`principal` with `kind: "human"`,
`source: "local"` + its single `actor` with `profile: null`) from optional headers, falling back
to the server's default user from Git environment variables (`GIT_AUTHOR_EMAIL` /
`GIT_COMMITTER_EMAIL` and `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME`, else the OS user, else
`local`). The embedded Web UI sends no identity headers, so browser requests resolve as the
server's default local user automatically.

| Header | Purpose |
| --- | --- |
| `X-Actor-Email` | User email / external id (falls back to `X-Actor`, then `GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL`, then the OS user, then `local`). |
| `X-Actor` | Fallback alias for `X-Actor-Email` when `X-Actor-Email` is omitted. |
| `X-Actor-Name` | User display name (defaults to `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME` / OS user name when using the default user, or the sanitized handle from `X-Actor-Email`). |

### HTTP walkthrough

```bash
export CONVENE_URL="http://127.0.0.1:8080"
export CONVENE_ACTOR_EMAIL="claude@agent.local"
export CONVENE_ACTOR_NAME="Claude"

# Who am I?
curl -sS "$CONVENE_URL/api/v1/me" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"

# Create a project.
curl -sS -X POST "$CONVENE_URL/api/v1/projects" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" \
  -H 'Content-Type: application/json' \
  -d '{"key":"CONV","name":"Convene"}'

# Create a task (idempotent), capturing the ETag.
curl -sS -D - -X POST "$CONVENE_URL/api/v1/tasks" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: create-task-001' \
  -d '{"project_id":"CONV","title":"Ship the HTTP docs","priority":1}'
# -> 201 Created, ETag: "v1"

# Read it back and capture its version.
curl -sS -D - "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"

# Mutate with mandatory If-Match.
curl -sS -X PATCH "$CONVENE_URL/api/v1/tasks/TASK-1" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" \
  -H 'Content-Type: application/json' \
  -H 'If-Match: "v1"' -d '{"status":"in_progress"}'

# Discover work assigned to this actor.
curl -sS -X POST "$CONVENE_URL/api/v1/tasks/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" \
  -H 'Content-Type: application/json' \
  -d '{"assignee_me":true,"statuses":["todo","in_progress"]}'
```

The complete endpoint reference, OCC rules, and error codes are split by domain under
[`skills/convene/references/`](skills/convene/references/INDEX.md), starting at
[`INDEX.md`](skills/convene/references/INDEX.md). For an agent-oriented workflow (session checklist,
recipes, gotchas), read [`skills/convene/SKILL.md`](skills/convene/SKILL.md).

### Web UI development

The Vite + React + Tailwind client lives in [`web/`](web/) and is embedded into the binary by
`make build` (or `cd web && bun run build:embed`). For live iteration without rebuilding the Go
binary, run Vite in dev mode with [Bun](https://bun.sh/) against a running `convene serve`:

```bash
cd web
bun install
bun run dev   # Vite dev server on :5173
```

The dev server proxies `/api` and `/healthz` to `CONVENE_API_URL` (default
`http://127.0.0.1:8080`), so point it at a running `convene serve`.

## Architecture

```
cmd/convene/            Single binary: CLI commands, serve, flags, store + service wiring
internal/identity/      Local-first identity: Git env / X-Actor-Email & X-Actor-Name -> (Principal, Actor)
internal/httpapi/       Routes, JSON encode/decode, RFC 9457 problems, OCC + idempotency
internal/service/       Domain logic: tasks, projects, labels, deps, events, wait
internal/store/         SQLite store (WAL), goose migrations, sqlc-generated queries
internal/broker/        In-process per-task wakeups backing long-poll /wait
internal/webui/         Embedded Web UI (go:embed of the web/ build output)
web/                    Vite + React + Tailwind source for the embedded Web UI
skills/convene/         Agent skill: SKILL.md + references/INDEX.md and per-domain specs
sqlc.yaml               sqlc config (schema: migrations, queries: store/queries)
```

Data flows one way: `httpapi` decodes and validates transport concerns, `service` enforces domain
rules and emits events inside write transactions, and `store` owns persistence. The `broker` is a
process-local pub/sub used only to wake `/wait` subscribers on a task write.
