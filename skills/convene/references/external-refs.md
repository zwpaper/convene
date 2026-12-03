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
| `POST /api/v1/external-refs/query` | `{entity_type, entity_id}` (**body required**) | `200 {external_refs:[ExternalRef…]}` |
| `POST /api/v1/external-refs/lookup` | `{provider, external_id, entity_type?}` | `200 ExternalRef` |
| `DELETE /api/v1/external-refs` | `{entity_type, entity_id, provider, external_id}` (**body required**) | `204 No Content` |

- `entity_type` ∈ `task` | `project`; `entity_id` is a task ref or project UUID/key.
- `provider`, `external_id`, and `entity_id` are required.
- `metadata` is arbitrary JSON, stored compacted; invalid JSON ⇒ `400 validation_error`.
- Upsert is **`200`** (not `201`) and creates or updates the link.
- A `(provider, external_id, entity_type)` triple already linked elsewhere ⇒ `409 conflict`.
- Lookup defaults `entity_type` to `task`; a miss ⇒ `404 not_found`.
- `query` returns every ref linked to the entity (empty array when none); an unknown entity ⇒
  `404 not_found`.
- `DELETE` is idempotent (returns `204` even when the link was already absent); deleting a ref on a
  task appends a `task.external_ref_deleted` activity event.
- Upserting a ref on a task appends a `task.external_ref_upserted` activity event.

```bash
# Upsert
curl -sS -X POST "$CONVENE_URL/api/v1/external-refs" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"entity_type":"task","entity_id":"TASK-1","provider":"github","external_id":"org/repo#42","external_url":"https://github.com/org/repo/pull/42","metadata":{"pr":42}}'

# Lookup
curl -sS -X POST "$CONVENE_URL/api/v1/external-refs/lookup" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"provider":"github","external_id":"org/repo#42","entity_type":"task"}'

# Query all refs for an entity
curl -sS -X POST "$CONVENE_URL/api/v1/external-refs/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"entity_type":"task","entity_id":"TASK-1"}'

# Delete a link
curl -sS -X DELETE "$CONVENE_URL/api/v1/external-refs" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"entity_type":"task","entity_id":"TASK-1","provider":"github","external_id":"org/repo#42"}'
```
