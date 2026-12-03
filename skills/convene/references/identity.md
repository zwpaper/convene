# Convene — identity & health

## `GET /healthz`

Unauthenticated. Pings the database with a 2s timeout.

| Status | Body | When |
| --- | --- | --- |
| `200` | `{"status":"ok"}` | Store reachable. |
| `503` | `{"status":"unavailable"}` | Store nil or ping failed. |

```bash
curl -sS "$CONVENE_URL/healthz"
```

## `GET /api/v1/me`

Returns the resolved `{actor, principal}` for the caller. No `can`/capabilities field.

```bash
curl -sS "$CONVENE_URL/api/v1/me" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

```json
{
  "actor": {
    "id": "018f…", "principal_id": "018f…", "profile": null,
    "handle": "planner", "display_name": "Planner", "avatar_url": null,
    "created_at": 1700000000000, "updated_at": 1700000000000
  },
  "principal": {
    "id": "018f…", "kind": "human", "source": "local",
    "external_id": "planner@agent.local", "handle": "planner",
    "display_name": "Planner", "avatar_url": null,
    "created_at": 1700000000000, "updated_at": 1700000000000
  }
}
```

## Local-first 1D identity resolution

Every user resolves to a 1D identity (`kind: "human"`, `source: "local"`, `profile: null`), with
no external identity provider.

- **CLI (`convene`)**: reads `GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL` (falling back to OS
  username, then `"local"`) and `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME` (falling back to OS user
  name, then the sanitized handle).
- **HTTP (`convene serve`)**: reads optional headers and falls back to the same Git environment
  variables / OS user default, so a plain browser or `curl` call works with zero configuration.

| Header | Effect |
| --- | --- |
| `X-Actor-Email` | User email / external id. Falls back to `X-Actor`, then `GIT_AUTHOR_EMAIL` / `GIT_COMMITTER_EMAIL`, then OS username, then `local`. |
| `X-Actor` | Fallback alias for `X-Actor-Email` when `X-Actor-Email` is omitted. |
| `X-Actor-Name` | User display name. Defaults to `GIT_AUTHOR_NAME` / `GIT_COMMITTER_NAME` / OS user name when using the default user, or the sanitized handle (`email` before `@`) when `X-Actor-Email`/`X-Actor` is set. |

Derived 1D record:

- `principal`: `kind: "human"`, `source: "local"`, `external_id: email`, `handle: sanitizeHandle(email)`
  (part before `@`, or whole `email` if there is no `@`), `display_name: name`.
- `actor`: `principal_id: principal.id`, `profile: null`, `handle: sanitizeHandle(email)`,
  `display_name: name`.

## `GET /api/v1/actors`

Returns every registered actor, oldest first (`ORDER BY created_at ASC, id ASC`).

```bash
curl -sS "$CONVENE_URL/api/v1/actors" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

```json
{"actors":[{"id":"018f…","principal_id":"018f…","profile":null,"handle":"alice","display_name":"Alice","avatar_url":null,"created_at":1700000000000,"updated_at":1700000000000}]}
```

## Identity failures

If the identity middleware cannot persist/resolve the caller, it returns an RFC 9457 problem:

| HTTP | `code` | Condition |
| --- | --- | --- |
| `500` | `identity_resolution_failed` | Identity persistence failed. |
