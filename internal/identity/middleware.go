package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os/user"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const localSource = "local"

// Config configures the local-first identity middleware.
type Config struct {
	// DefaultActor is the actor external_id used when X-Actor is omitted.
	// If empty, defaults to the current OS username, falling back to "local".
	DefaultActor string
	// DefaultDisplayName is the display name used for the default actor when
	// X-Actor and X-Actor-Name are omitted.
	DefaultDisplayName string
	// ErrorHandler optionally overrides error serialization.
	ErrorHandler func(w http.ResponseWriter, r *http.Request, status int, code, title, detail string)
}

// DefaultLocalActor returns the current OS username or "local" if unavailable.
func DefaultLocalActor() string {
	if u, err := user.Current(); err == nil {
		if name := strings.TrimSpace(u.Username); name != "" {
			return name
		}
	}
	return "local"
}

// Middleware resolves local-first 1D caller identity from optional X-Actor-Profile,
// X-Actor, and X-Actor-Name headers (falling back to cfg.DefaultActor for
// zero-friction local browser access) and injects Caller into context.
func Middleware(s *store.Store, cfg Config) func(http.Handler) http.Handler {
	defaultActor := strings.TrimSpace(cfg.DefaultActor)
	if defaultActor == "" {
		defaultActor = DefaultLocalActor()
	}
	defaultDisplayName := strings.TrimSpace(cfg.DefaultDisplayName)

	writeErr := cfg.ErrorHandler
	if writeErr == nil {
		writeErr = defaultWriteProblem
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			profilePtr, ok := parseActorProfile(w, r, writeErr)
			if !ok {
				return
			}

			var actorID, displayName, profile string
			if profilePtr != nil {
				profile = *profilePtr
			} else {
				rawActor := strings.TrimSpace(r.Header.Get("X-Actor"))
				actorID = rawActor
				if actorID == "" {
					actorID = defaultActor
				}

				displayName = strings.TrimSpace(r.Header.Get("X-Actor-Name"))
				if displayName == "" && rawActor == "" && defaultDisplayName != "" {
					displayName = defaultDisplayName
				}
			}

			caller, err := ResolveLocalCaller(r.Context(), s, actorID, displayName, profile)
			if err != nil {
				writeErr(w, r, http.StatusInternalServerError, "identity_resolution_failed", "Internal Server Error", "failed to resolve caller identity")
				return
			}

			next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), caller)))
		})
	}
}

// ResolveLocalCaller performs the 1D principals + actors JIT upsert using
// source="local", shared by both the direct CLI and HTTP middleware.
// When profile is non-empty, it is used directly as the 1D agent identity
// (kind="agent", profile=nil). Otherwise actorExternalID (defaulting to
// DefaultLocalActor()) resolves as a human identity (kind="human", profile=nil).
func ResolveLocalCaller(ctx context.Context, st *store.Store, actorExternalID, displayName, profile string) (Caller, error) {
	var (
		effectiveID     string
		effectiveHandle string
		effectiveName   string
		kind            string
	)

	if profile != "" {
		if err := ValidateProfile(profile); err != nil {
			return Caller{}, err
		}
		effectiveID = profile
		effectiveHandle = profile
		effectiveName = profile
		kind = "agent"
	} else {
		extID := strings.TrimSpace(actorExternalID)
		if extID == "" {
			extID = DefaultLocalActor()
		}
		effectiveID = extID
		effectiveHandle = sanitizeHandle(extID)
		effectiveName = strings.TrimSpace(displayName)
		if effectiveName == "" {
			effectiveName = effectiveHandle
		}
		kind = "human"
	}

	return resolveOrUpsertCaller(ctx, st, kind, effectiveID, effectiveHandle, effectiveName)
}

func parseActorProfile(
	w http.ResponseWriter,
	r *http.Request,
	writeErr func(w http.ResponseWriter, r *http.Request, status int, code, title, detail string),
) (*string, bool) {
	profileVals := r.Header.Values("X-Actor-Profile")
	if len(profileVals) > 1 {
		writeErr(w, r, http.StatusBadRequest, "invalid_actor_profile", "Bad Request", "multiple X-Actor-Profile headers are not allowed")
		return nil, false
	}
	if len(profileVals) == 1 {
		if err := ValidateProfile(profileVals[0]); err != nil {
			writeErr(w, r, http.StatusBadRequest, "invalid_actor_profile", "Bad Request", err.Error())
			return nil, false
		}
		prof := profileVals[0]
		return &prof, true
	}
	return nil, true
}

func sanitizeHandle(externalID string) string {
	if at := strings.IndexByte(externalID, '@'); at > 0 {
		return externalID[:at]
	}
	return externalID
}

func resolveOrUpsertCaller(
	ctx context.Context,
	s *store.Store,
	kind string,
	externalID string,
	handle string,
	displayName string,
) (Caller, error) {
	rq := s.ReadQueries()
	principal, pErr := rq.GetPrincipalByExternal(ctx, sqlcgen.GetPrincipalByExternalParams{
		Source:     localSource,
		ExternalID: externalID,
	})
	if pErr == nil && principalMatches(principal, kind, handle, displayName) {
		actor, aErr := rq.GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
			PrincipalID: principal.ID,
			Profile:     nil,
		})
		if aErr == nil && actorMatches(actor, handle, displayName) {
			return Caller{Principal: principal, Actor: actor}, nil
		}
	}

	var result Caller
	now := time.Now().UnixMilli()
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.GetPrincipalByExternal(ctx, sqlcgen.GetPrincipalByExternalParams{
			Source:     localSource,
			ExternalID: externalID,
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) || !principalMatches(p, kind, handle, displayName) {
			pid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			p, err = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
				ID:          pid,
				Kind:        kind,
				Source:      localSource,
				ExternalID:  externalID,
				Handle:      handle,
				DisplayName: displayName,
				AvatarUrl:   nil,
				CreatedAt:   now,
				UpdatedAt:   now,
			})
			if err != nil {
				return err
			}
		}

		a, err := q.GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
			PrincipalID: p.ID,
			Profile:     nil,
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) || !actorMatches(a, handle, displayName) {
			aid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			a, err = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
				ID:          aid,
				PrincipalID: p.ID,
				Profile:     nil,
				Handle:      handle,
				DisplayName: displayName,
				AvatarUrl:   nil,
				CreatedAt:   now,
				UpdatedAt:   now,
			})
			if err != nil {
				return err
			}
		}

		result = Caller{Principal: p, Actor: a}
		return nil
	})
	if err != nil {
		return Caller{}, err
	}
	return result, nil
}

func principalMatches(p sqlcgen.Principal, kind, handle, displayName string) bool {
	return p.Kind == kind &&
		p.Handle == handle &&
		p.DisplayName == displayName &&
		p.AvatarUrl == nil
}

func actorMatches(a sqlcgen.Actor, handle, displayName string) bool {
	return a.Handle == handle &&
		a.DisplayName == displayName &&
		a.AvatarUrl == nil
}

func defaultWriteProblem(w http.ResponseWriter, r *http.Request, status int, code, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":     "https://convene.invalid/problems/" + code,
		"title":    title,
		"status":   status,
		"detail":   detail,
		"instance": r.URL.RequestURI(),
		"code":     code,
	})
}
