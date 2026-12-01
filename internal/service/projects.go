package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// CreateProjectInput defines fields for creating a project.
type CreateProjectInput struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// UpdateProjectInput defines fields for updating a project.
type UpdateProjectInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Archived    *bool   `json:"archived"`
}

// CreateProject creates a new project owned by caller.Actor.
func (s *Service) CreateProject(ctx context.Context, caller identity.Caller, input CreateProjectInput) (sqlcgen.Project, error) {
	key := strings.TrimSpace(input.Key)
	name := strings.TrimSpace(input.Name)
	if key == "" {
		return sqlcgen.Project{}, validationErr("project key is required")
	}
	if len(key) > 32 {
		return sqlcgen.Project{}, validationErr("project key must be at most 32 characters")
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return sqlcgen.Project{}, validationErr("project key must not contain whitespace or control characters")
		}
	}
	if name == "" {
		return sqlcgen.Project{}, validationErr("project name is required")
	}

	id, err := store.NewUUIDv7()
	if err != nil {
		return sqlcgen.Project{}, err
	}
	now := time.Now().UnixMilli()

	var project sqlcgen.Project
	err = s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		project, txErr = q.CreateProject(ctx, sqlcgen.CreateProjectParams{
			ID:          id,
			Key:         key,
			Name:        name,
			Description: input.Description,
			CreatedBy:   caller.Actor.ID,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			if isUniqueConstraintErr(txErr) {
				return conflictErr(fmt.Sprintf("project key %q already exists", key))
			}
			return txErr
		}
		return nil
	})
	if err != nil {
		return sqlcgen.Project{}, err
	}
	return project, nil
}

// ListProjects returns projects ordered by creation time.
func (s *Service) ListProjects(ctx context.Context, includeArchived bool) ([]sqlcgen.Project, error) {
	return s.store.ReadQueries().ListProjects(ctx, includeArchived)
}

// GetProject resolves a project by ID or key.
func (s *Service) GetProject(ctx context.Context, idOrKey string) (sqlcgen.Project, error) {
	return resolveProject(ctx, s.store.ReadQueries(), idOrKey)
}

// UpdateProject updates project metadata and/or archive status.
func (s *Service) UpdateProject(ctx context.Context, _ identity.Caller, idOrKey string, input UpdateProjectInput) (sqlcgen.Project, error) {
	if input.Name != nil && strings.TrimSpace(*input.Name) == "" {
		return sqlcgen.Project{}, validationErr("project name must not be empty")
	}

	var updated sqlcgen.Project
	now := time.Now().UnixMilli()
	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		proj, err := resolveProject(ctx, q, idOrKey)
		if err != nil {
			return err
		}

		name := proj.Name
		if input.Name != nil {
			name = strings.TrimSpace(*input.Name)
		}
		desc := proj.Description
		if input.Description != nil {
			desc = *input.Description
		}

		updated, err = q.UpdateProject(ctx, sqlcgen.UpdateProjectParams{
			Name:        name,
			Description: desc,
			UpdatedAt:   now,
			ID:          proj.ID,
		})
		if err != nil {
			return err
		}

		if input.Archived != nil {
			var archivedAt *int64
			if *input.Archived {
				if proj.ArchivedAt != nil {
					archivedAt = proj.ArchivedAt
				} else {
					archivedAt = &now
				}
			}
			updated, err = q.ArchiveProject(ctx, sqlcgen.ArchiveProjectParams{
				ArchivedAt: archivedAt,
				UpdatedAt:  now,
				ID:         proj.ID,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return sqlcgen.Project{}, err
	}
	return updated, nil
}

// DeleteProject deletes a project by ID or key.
func (s *Service) DeleteProject(ctx context.Context, _ identity.Caller, idOrKey string) error {
	return s.store.WithWriteTxConn(ctx, func(conn *sql.Conn, q *sqlcgen.Queries) error {
		proj, err := resolveProject(ctx, q, idOrKey)
		if err != nil {
			return err
		}
		// Clear intra-task reply references before CASCADE deletion of tasks -> events.
		if _, err := conn.ExecContext(ctx, `UPDATE events SET parent_event_id = NULL WHERE task_id IN (SELECT id FROM tasks WHERE project_id = ?)`, proj.ID); err != nil {
			return err
		}
		// Clean up polymorphic external_refs for the project and its tasks.
		if _, err := conn.ExecContext(ctx, `DELETE FROM external_refs WHERE (entity_type = 'project' AND entity_id = ?) OR (entity_type = 'task' AND entity_id IN (SELECT id FROM tasks WHERE project_id = ?))`, proj.ID, proj.ID); err != nil {
			return err
		}
		return q.DeleteProject(ctx, proj.ID)
	})
}

func resolveProject(ctx context.Context, q *sqlcgen.Queries, idOrKey string) (sqlcgen.Project, error) {
	ref := strings.TrimSpace(idOrKey)
	if ref == "" {
		return sqlcgen.Project{}, validationErr("project reference must not be empty")
	}
	proj, err := q.GetProjectByID(ctx, ref)
	if err == nil {
		return proj, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Project{}, err
	}
	proj, err = q.GetProjectByKey(ctx, ref)
	if err == nil {
		return proj, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Project{}, notFoundErr(fmt.Sprintf("project %q not found", idOrKey))
	}
	return sqlcgen.Project{}, err
}
