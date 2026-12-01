# Convene HTTP reference — index

The HTTP surface is split into focused specs so you can load only what a task needs. Read
[`conventions.md`](conventions.md) first — it holds the rules (identity headers, task refs,
optimistic concurrency, idempotency, error codes) that every other spec assumes.

| If you need… | Read |
| --- | --- |
| Identity headers, dual task refs (`TASK-<n>`/UUID/`#<n>`), mandatory `If-Match` OCC (`428`/`412`), `Idempotency-Key`, RFC 9457 error codes | [`conventions.md`](conventions.md) |
| `GET /healthz` (DB-aware `200`/`503`), `GET /api/v1/me`, `GET /api/v1/actors` | [`identity.md`](identity.md) |
| Projects CRUD/query (`POST /projects`, `POST /projects/query`, `GET/PATCH /projects/{id}`) and Labels (`POST /labels`, `POST /labels/query`) | [`projects-labels.md`](projects-labels.md) |
| Task create/query/get/patch/delete, shortcuts (`complete`, `reopen`, `assign`, `unassign`, `move`), task labels & dependencies | [`tasks.md`](tasks.md) |
| Comments, `events/query` timeline, `task.unblocked`, and `POST /tasks/{ref}/wait` long-poll | [`events-wait.md`](events-wait.md) |
| External refs upsert & lookup (`POST /external-refs`, `POST /external-refs/lookup`) | [`external-refs.md`](external-refs.md) |

Every route is served by `convened` and mirrors `internal/httpapi/server.go` plus the handlers in
`internal/httpapi/handlers_*.go`. All routes are relative to the server root
(`https://convene.<tailnet>.ts.net`); every `/api/v1/*` route is Tailscale-authenticated.
