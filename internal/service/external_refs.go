package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

// UpsertExternalRefInput defines fields for linking an external reference.
type UpsertExternalRefInput struct {
	EntityType  string          `json:"entity_type"`
	EntityID    string          `json:"entity_id"`
	Provider    string          `json:"provider"`
	ExternalID  string          `json:"external_id"`
	ExternalURL *string         `json:"external_url"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
}

// UpsertExternalRef links or updates an external reference on a task or project.
func (s *Service) UpsertExternalRef(ctx context.Context, caller identity.Caller, input UpsertExternalRefInput) (sqlcgen.ExternalRef, error) {
	entityType := strings.TrimSpace(input.EntityType)
	if entityType != "task" && entityType != "project" {
		return sqlcgen.ExternalRef{}, validationErr("entity_type must be 'task' or 'project'")
	}

	entityRef := strings.TrimSpace(input.EntityID)
	if entityRef == "" {
		return sqlcgen.ExternalRef{}, validationErr("entity_id is required")
	}

	provider := strings.TrimSpace(input.Provider)
	if provider == "" {
		return sqlcgen.ExternalRef{}, validationErr("provider is required")
	}

	extID := strings.TrimSpace(input.ExternalID)
	if extID == "" {
		return sqlcgen.ExternalRef{}, validationErr("external_id is required")
	}

	metaStr := "{}"
	rawMeta := bytes.TrimSpace(input.Metadata)
	if len(rawMeta) > 0 && !bytes.Equal(rawMeta, []byte("null")) {
		if !json.Valid(rawMeta) {
			return sqlcgen.ExternalRef{}, validationErr("metadata must be valid JSON")
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, rawMeta); err != nil {
			return sqlcgen.ExternalRef{}, validationErr("metadata must be valid JSON")
		}
		metaStr = buf.String()
	}

	now := time.Now().UnixMilli()
	var (
		ref          sqlcgen.ExternalRef
		notifyTaskID string
	)

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var canonicalID string
		switch entityType {
		case "task":
			t, err := s.resolveTask(ctx, q, entityRef)
			if err != nil {
				return err
			}
			canonicalID = t.ID
			notifyTaskID = t.ID
		case "project":
			p, err := resolveProject(ctx, q, entityRef)
			if err != nil {
				return err
			}
			canonicalID = p.ID
		}

		var err error
		ref, err = q.UpsertExternalRef(ctx, sqlcgen.UpsertExternalRefParams{
			EntityType:  entityType,
			EntityID:    canonicalID,
			Provider:    provider,
			ExternalID:  extID,
			ExternalUrl: input.ExternalURL,
			Metadata:    metaStr,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if err != nil {
			if isUniqueConstraintErr(err) {
				return conflictErr(fmt.Sprintf("external ref (%s, %s, %s) is already linked to another entity", provider, extID, entityType))
			}
			return err
		}

		if entityType == "task" {
			return appendTaskEvent(ctx, q, canonicalID, caller.Actor.ID, "task.external_ref_upserted", "activity", map[string]any{
				"provider":    provider,
				"external_id": extID,
			}, now)
		}
		return nil
	})
	if err != nil {
		return sqlcgen.ExternalRef{}, err
	}

	if notifyTaskID != "" {
		s.broker.Notify(notifyTaskID)
	}
	return ref, nil
}

// ListExternalRefs returns all external refs for an entity.
func (s *Service) ListExternalRefs(ctx context.Context, entityType, entityID string) ([]sqlcgen.ExternalRef, error) {
	et := strings.TrimSpace(entityType)
	if et != "task" && et != "project" {
		return nil, validationErr("entity_type must be 'task' or 'project'")
	}

	rq := s.store.ReadQueries()
	var canonicalID string
	switch et {
	case "task":
		t, err := s.resolveTask(ctx, rq, entityID)
		if err != nil {
			return nil, err
		}
		canonicalID = t.ID
	case "project":
		p, err := resolveProject(ctx, rq, entityID)
		if err != nil {
			return nil, err
		}
		canonicalID = p.ID
	}

	return rq.ListExternalRefsByEntity(ctx, sqlcgen.ListExternalRefsByEntityParams{
		EntityType: et,
		EntityID:   canonicalID,
	})
}

// LookupExternalRef resolves an external reference by provider, external_id, and entity_type.
func (s *Service) LookupExternalRef(ctx context.Context, provider, externalID, entityType string) (sqlcgen.ExternalRef, error) {
	prov := strings.TrimSpace(provider)
	if prov == "" {
		return sqlcgen.ExternalRef{}, validationErr("provider is required")
	}
	extID := strings.TrimSpace(externalID)
	if extID == "" {
		return sqlcgen.ExternalRef{}, validationErr("external_id is required")
	}
	et := strings.TrimSpace(entityType)
	if et == "" {
		et = "task"
	}
	if et != "task" && et != "project" {
		return sqlcgen.ExternalRef{}, validationErr("entity_type must be 'task' or 'project'")
	}

	ref, err := s.store.ReadQueries().GetExternalRefByProviderID(ctx, sqlcgen.GetExternalRefByProviderIDParams{
		Provider:   prov,
		ExternalID: extID,
		EntityType: et,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlcgen.ExternalRef{}, notFoundErr(fmt.Sprintf("external ref (%s, %s) not found", prov, extID))
		}
		return sqlcgen.ExternalRef{}, err
	}
	return ref, nil
}

// DeleteExternalRefInput defines fields for removing an external reference.
type DeleteExternalRefInput struct {
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	Provider   string `json:"provider"`
	ExternalID string `json:"external_id"`
}

// DeleteExternalRef removes an external reference from a task or project.
func (s *Service) DeleteExternalRef(ctx context.Context, caller identity.Caller, input DeleteExternalRefInput) error {
	entityType := strings.TrimSpace(input.EntityType)
	if entityType != "task" && entityType != "project" {
		return validationErr("entity_type must be 'task' or 'project'")
	}
	entityRef := strings.TrimSpace(input.EntityID)
	if entityRef == "" {
		return validationErr("entity_id is required")
	}
	provider := strings.TrimSpace(input.Provider)
	if provider == "" {
		return validationErr("provider is required")
	}
	extID := strings.TrimSpace(input.ExternalID)
	if extID == "" {
		return validationErr("external_id is required")
	}

	now := time.Now().UnixMilli()
	var notifyTaskID string

	err := s.store.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var canonicalID string
		switch entityType {
		case "task":
			t, err := s.resolveTask(ctx, q, entityRef)
			if err != nil {
				return err
			}
			canonicalID = t.ID
		case "project":
			p, err := resolveProject(ctx, q, entityRef)
			if err != nil {
				return err
			}
			canonicalID = p.ID
		}

		n, err := q.DeleteExternalRef(ctx, sqlcgen.DeleteExternalRefParams{
			EntityType: entityType,
			EntityID:   canonicalID,
			Provider:   provider,
			ExternalID: extID,
		})
		if err != nil {
			return err
		}
		if n > 0 && entityType == "task" {
			notifyTaskID = canonicalID
			return appendTaskEvent(ctx, q, canonicalID, caller.Actor.ID, "task.external_ref_deleted", "activity", map[string]any{
				"provider":    provider,
				"external_id": extID,
			}, now)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if notifyTaskID != "" {
		s.broker.Notify(notifyTaskID)
	}
	return nil
}
