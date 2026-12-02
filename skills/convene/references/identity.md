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
curl -sS "$CONVENE_URL/api/v1/me" -H "X-Actor-Profile: $CONVENE_ACTOR"
```

```json
{
  "actor": {
    "id": "018f…", "principal_id": "018f…", "profile": null,
    "handle": "planner", "display_name": "planner", "avatar_url": null,
    "created_at": 1700000000000, "updated_at": 1700000000000
  },
  "principal": {
    "id": "018f…", "kind": "agent", "source": "local",
    "external_id": "planner", "handle": "planner",
    "display_name": "planner", "avatar_url": null,
    "created_at": 1700000000000, "updated_at": 1700000000000
  }
}
```

## Local-first 1D identity resolution

The identity middleware resolves each request to a clean **1D identity** from optional headers,
with no external identity provider. If no header is present the request resolves as the server's
local actor, so a plain browser or `curl` call just works.

| Header | Effect |
| --- | --- |
| `X-Actor-Profile` | Direct 1D agent identity (overrides `X-Actor` and the default local actor). At most **one** value; must be non-empty, ≤64 chars, and contain no whitespace, control characters, `+`, or `]`. |
| `X-Actor` | Human actor external id when `X-Actor-Profile` is omitted. Defaults to the server's local actor (`--actor`, else the OS user, else `local`). |
| `X-Actor-Name` | Human actor display name when `X-Actor-Profile` is omitted. Defaults to the sanitized `X-Actor` handle. |

Derived 1D identity:

- **With `X-Actor-Profile: p`** — acts directly as the 1D agent `p`: `principal` has
  `kind: "agent"`, `source: "local"`, `external_id: p`, `handle: p`, `display_name: p`; its
  single `actor` has `profile: null`, `handle: p`, `display_name: p`.
- **Without `X-Actor-Profile`** — resolves from `X-Actor` (or the default local actor): `principal`
  has `kind: "human"`, `source: "local"`, `external_id` = the actor id, `handle` = the part before
  `@` (or the whole id if there is no `@`), `display_name` = `X-Actor-Name` (or `handle`); its
  single `actor` has `profile: null`, `handle`, and `display_name`.

## `GET /api/v1/actors`

Returns every registered actor, oldest first (`ORDER BY created_at ASC, id ASC`).

```bash
curl -sS "$CONVENE_URL/api/v1/actors" -H "X-Actor-Profile: $CONVENE_ACTOR"
```

```json
{"actors":[{"id":"018f…","principal_id":"018f…","profile":null,"handle":"alice","display_name":"Alice","avatar_url":null,"created_at":1700000000000,"updated_at":1700000000000}]}
```

## Identity failures

The identity middleware rejects a request before it reaches a handler. Bodies are RFC 9457 problems
with the codes below.

| HTTP | `code` | Condition |
| --- | --- | --- |
| `400` | `invalid_actor_profile` | `X-Actor-Profile` is empty, duplicated, or invalid. |
| `500` | `identity_resolution_failed` | Identity persistence failed. |
