# Convene — external refs

External refs link a Convene task or project to an identifier in another system. They do **not**
use `If-Match` / OCC or `Idempotency-Key`.

## ExternalRef object

```json
{"entity_type": "task", "entity_id": "018f…", "provider": "github",
 "external_id": "org/repo#42", "external_url": "https://…", "metadata": "{\"pr\":42}",
 "created_at": 1700000000000, "updated_at": 1700000000000}
```

`metadata` is a JSON **string** (defaults to `{}`).

## Endpoints

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/external-refs` | `{entity_type, entity_id, provider, external_id, external_url?, metadata?}` | `200 ExternalRef` |
| `POST /api/v1/external-refs/lookup` | `{provider, external_id, entity_type?}` | `200 ExternalRef` |

- `entity_type` ∈ `task` | `project`; `entity_id` is a task ref or project UUID/key.
- `provider`, `external_id`, and `entity_id` are required.
- `metadata` is arbitrary JSON, stored compacted; invalid JSON ⇒ `400 validation_error`.
- Upsert is **`200`** (not `201`) and creates or updates the link.
- A `(provider, external_id, entity_type)` triple already linked elsewhere ⇒ `409 conflict`.
- Lookup defaults `entity_type` to `task`; a miss ⇒ `404 not_found`.
- Upserting a ref on a task appends a `task.external_ref_upserted` activity event.

```bash
# Upsert
curl -sS -X POST "$CONVENE_URL/api/v1/external-refs" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"entity_type":"task","entity_id":"TASK-1","provider":"github","external_id":"org/repo#42","external_url":"https://github.com/org/repo/pull/42","metadata":{"pr":42}}'

# Lookup
curl -sS -X POST "$CONVENE_URL/api/v1/external-refs/lookup" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"provider":"github","external_id":"org/repo#42","entity_type":"task"}'
```
