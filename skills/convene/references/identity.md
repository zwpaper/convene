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
    "id": "018f…", "principal_id": "018f…", "profile": "planner",
    "handle": "alice/planner", "display_name": "planner", "avatar_url": null,
    "created_at": 1700000000000, "updated_at": 1700000000000
  },
  "principal": {
    "id": "018f…", "kind": "human", "source": "tailscale",
    "external_id": "alice@tailnet.ts.net", "handle": "alice",
    "display_name": "Alice", "avatar_url": "https://…",
    "created_at": 1700000000000, "updated_at": 1700000000000
  }
}
```

Derived identity:

- **Principal** — `kind: "human"`, `source: "tailscale"`, `external_id` = full login, `handle` =
  login local-part (before `@`) or the whole login if there is no `@`, `display_name` = decoded
  `Tailscale-User-Name` or the handle.
- **Actor** — with `X-Actor-Profile: p`: `handle` = `<human-handle>/p`, `display_name` = `p`,
  `avatar_url` = null. Without the header: `handle` = `<human-handle>`, `display_name` = the
  principal display name, `avatar_url` = the human avatar.

## `GET /api/v1/actors`

Returns every registered actor, oldest first (`ORDER BY created_at ASC, id ASC`).

```bash
curl -sS "$CONVENE_URL/api/v1/actors" -H "X-Actor-Profile: $CONVENE_ACTOR"
```

```json
{"actors":[{"id":"018f…","principal_id":"018f…","profile":null,"handle":"alice","display_name":"Alice","avatar_url":"https://…","created_at":1700000000000,"updated_at":1700000000000}]}
```

## Auth failures

The identity middleware rejects a request before it reaches a handler. Bodies are RFC 9457
problems with the codes below.

| HTTP | `code` | Condition |
| --- | --- | --- |
| `401` | `identity_mode_disabled` | Tailscale identity mode not enabled. |
| `401` | `untrusted_remote` | Remote address is not loopback. |
| `401` | `host_mismatch` | `Host` does not match configured `--tailscale-host`. |
| `401` | `unauthorized` | Missing `Tailscale-User-Login`. |
| `400` | `invalid_actor_profile` | `X-Actor-Profile` duplicated or invalid. |
| `500` | `identity_resolution_failed` | Identity persistence failed. |
