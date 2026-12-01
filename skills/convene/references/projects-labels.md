# Convene — projects & labels

Neither projects nor labels use `If-Match` / OCC or `Idempotency-Key`.

## Objects

### Project

```json
{
  "id": "018f…", "key": "CONV", "name": "Convene", "description": "…",
  "created_by": "…", "created_at": 1700000000000, "updated_at": 1700000000000,
  "archived_at": null
}
```

### Label

```json
{"id": "018f…", "name": "urgent", "color": null, "created_at": 1700000000000}
```

## Projects

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/projects` | `{key, name, description?}` | `201 Project` |
| `POST /api/v1/projects/query` | `{include_archived?}` (optional) | `200 {projects:[Project…]}` |
| `GET /api/v1/projects/{id}` | — | `200 Project` |
| `PATCH /api/v1/projects/{id}` | `{name?, description?, archived?}` | `200 Project` |

- `{id}` accepts a project UUID **or** key.
- `key` is required, ≤32 chars, no whitespace/control characters; `name` is required. A duplicate
  key ⇒ `409 conflict`.
- `archived:true` stamps `archived_at`; `archived:false` clears it.
- `POST /api/v1/projects/query` returns non-archived projects by default; set
  `"include_archived": true` to include archived ones. The body may be omitted (empty body is
  accepted).

```bash
# Create
curl -sS -X POST "$CONVENE_URL/api/v1/projects" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"key":"CONV","name":"Convene","description":"dogfood"}'

# List (optionally including archived)
curl -sS -X POST "$CONVENE_URL/api/v1/projects/query" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"include_archived":false}'

# Get by key or UUID
curl -sS "$CONVENE_URL/api/v1/projects/CONV" -H "X-Actor-Profile: $CONVENE_ACTOR"

# Update / archive
curl -sS -X PATCH "$CONVENE_URL/api/v1/projects/CONV" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"name":"Convene v1.1","archived":false}'
```

## Labels

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/labels` | `{name, color?}` | `201 Label` |
| `POST /api/v1/labels/query` | `{}` (optional) | `200 {labels:[Label…]}` |

- `name` is required; creating an existing name **updates its color** (upsert).
- `POST /api/v1/labels/query` accepts an optional (possibly empty) JSON body.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/labels" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' \
  -d '{"name":"urgent","color":"#ff0000"}'

curl -sS -X POST "$CONVENE_URL/api/v1/labels/query" \
  -H "X-Actor-Profile: $CONVENE_ACTOR" -H 'Content-Type: application/json' -d '{}'
```
