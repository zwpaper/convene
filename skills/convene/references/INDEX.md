# Convene HTTP reference — index

The HTTP surface is split into focused specs so you can load only what a task needs. Read
[`conventions.md`](conventions.md) first — it holds the rules (identity headers, task refs,
optimistic concurrency, idempotency, error codes) that every other spec assumes.

| If you need… | Read |
| --- | --- |
| Identity headers, dual task refs (`TASK-<n>`/UUID/`#<n>`), mandatory `If-Match` OCC (`428`/`412`), `Idempotency-Key`, RFC 9457 error codes | [`conventions.md`](conventions.md) |
| `GET /healthz` (DB-aware `200`/`503`), `GET /api/v1/me`, `GET /api/v1/actors` | [`identity.md`](identity.md) |
| Projects CRUD/query (`POST /projects`, `POST /projects/query`, `GET/PATCH/DELETE /projects/{id}`) and Labels (`POST /labels`, `POST /labels/query`, `PATCH/DELETE /labels/{id}`) | [`projects-labels.md`](projects-labels.md) |
| Task create/query/bulk/get/patch/delete/restore, shortcuts (`complete`, `reopen`, `assign`, `unassign`, `move`), task labels & dependencies, subtasks | [`tasks.md`](tasks.md) |
| Comments (create/edit/delete/replies), `events/query` timeline, `task.unblocked`, and `POST /tasks/{ref}/wait` long-poll (`503 shutting_down`) | [`events-wait.md`](events-wait.md) |
| External refs upsert/query/lookup/delete (`POST /external-refs`, `POST /external-refs/query`, `POST /external-refs/lookup`, `DELETE /external-refs`) | [`external-refs.md`](external-refs.md) |

Every route is served by `convene serve` and mirrors `internal/httpapi/server.go` plus the handlers
in `internal/httpapi/handlers_*.go`. All routes are relative to the server root
(`http://127.0.0.1:8080`); every `/api/v1/*` route resolves a local-first caller identity from the
optional `X-Actor-Email` / `X-Actor-Name` headers (see [`identity.md`](identity.md)).
