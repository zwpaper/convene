package store

import (
	"context"
	"fmt"

	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// ListActors returns all actors ordered by creation time and ID.
func (s *Store) ListActors(ctx context.Context) ([]sqlcgen.Actor, error) {
	const query = `SELECT id, principal_id, profile, handle, display_name, avatar_url, created_at, updated_at
FROM actors
ORDER BY created_at ASC, id ASC`

	rows, err := s.ReadDB.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: list actors: %w", err)
	}
	defer rows.Close()

	items := []sqlcgen.Actor{}
	for rows.Next() {
		var a sqlcgen.Actor
		if err := rows.Scan(
			&a.ID,
			&a.PrincipalID,
			&a.Profile,
			&a.Handle,
			&a.DisplayName,
			&a.AvatarUrl,
			&a.CreatedAt,
			&a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan actor: %w", err)
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate actors: %w", err)
	}
	return items, nil
}
