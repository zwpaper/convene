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
| `DELETE /api/v1/projects/{id}` | — | `204 No Content` |

- `{id}` accepts a project UUID **or** key.
- `key` is required, ≤32 chars, no whitespace/control characters; `name` is required. A duplicate
  key ⇒ `409 conflict`.
- `archived:true` stamps `archived_at`; `archived:false` clears it.
- `POST /api/v1/projects/query` returns non-archived projects by default; set
  `"include_archived": true` to include archived ones. The body may be omitted (empty body is
  accepted).
- `DELETE /api/v1/projects/{id}` is a hard delete that **cascades to every task in the project**
  (and their events, labels links, and dependencies). It returns `204` with no body; an unknown
  project ⇒ `404 not_found`.

```bash
# Create
curl -sS -X POST "$CONVENE_URL/api/v1/projects" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"key":"CONV","name":"Convene","description":"dogfood"}'

# List (optionally including archived)
curl -sS -X POST "$CONVENE_URL/api/v1/projects/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"include_archived":false}'

# Get by key or UUID
curl -sS "$CONVENE_URL/api/v1/projects/CONV" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"

# Update / archive
curl -sS -X PATCH "$CONVENE_URL/api/v1/projects/CONV" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"name":"Convene v1.2","archived":false}'

# Delete (cascades to the project's tasks)
curl -sS -X DELETE "$CONVENE_URL/api/v1/projects/CONV" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```

## Labels

| Method & path | Body | Success |
| --- | --- | --- |
| `POST /api/v1/labels` | `{name, color?}` | `201 Label` |
| `POST /api/v1/labels/query` | `{}` (optional) | `200 {labels:[Label…]}` |
| `PATCH /api/v1/labels/{id}` | `{name?, color?}` | `200 Label` |
| `DELETE /api/v1/labels/{id}` | — | `204 No Content` |

- `{id}` is a label UUID **or** name.
- `name` is required; creating an existing name **updates its color** (upsert).
- `PATCH` requires at least one of `name`/`color`; sending `"color": null` clears the color, and a
  rename that collides with another label ⇒ `409 conflict`.
- `DELETE` detaches the label from every task; an unknown label ⇒ `404 not_found`.
- `POST /api/v1/labels/query` accepts an optional (possibly empty) JSON body.

```bash
curl -sS -X POST "$CONVENE_URL/api/v1/labels" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"name":"urgent","color":"#ff0000"}'

curl -sS -X POST "$CONVENE_URL/api/v1/labels/query" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' -d '{}'

# Rename / recolor (by UUID or name)
curl -sS -X PATCH "$CONVENE_URL/api/v1/labels/urgent" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME" -H 'Content-Type: application/json' \
  -d '{"name":"p1-urgent","color":null}'

# Delete
curl -sS -X DELETE "$CONVENE_URL/api/v1/labels/urgent" \
  -H "X-Actor-Email: $CONVENE_ACTOR_EMAIL" -H "X-Actor-Name: $CONVENE_ACTOR_NAME"
```
