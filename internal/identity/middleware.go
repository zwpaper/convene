package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const localSource = "local"

// Config configures the local-first identity middleware.
type Config struct {
	// DefaultEmail is the user email/identifier used when X-Actor-Email and X-Actor are omitted.
	// If empty, defaults to DefaultUserFromEnv().
	DefaultEmail string
	// DefaultName is the display name used for the default user when X-Actor-Email, X-Actor,
	// and X-Actor-Name are omitted.
	DefaultName string
	// ErrorHandler optionally overrides error serialization.
	ErrorHandler func(w http.ResponseWriter, r *http.Request, status int, code, title, detail string)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// DefaultUserFromEnv resolves the default local user's email and display name from
// Git environment variables, falling back to the current OS user and finally "local".
func DefaultUserFromEnv() (email, name string) {
	var osUsername, osName string
	if u, err := user.Current(); err == nil {
		osUsername = strings.TrimSpace(u.Username)
		osName = strings.TrimSpace(u.Name)
	}

	email = firstNonEmpty(
		os.Getenv("GIT_AUTHOR_EMAIL"),
		os.Getenv("GIT_COMMITTER_EMAIL"),
		osUsername,
		"local",
	)
	name = firstNonEmpty(
		os.Getenv("GIT_AUTHOR_NAME"),
		os.Getenv("GIT_COMMITTER_NAME"),
		osName,
		sanitizeHandle(email),
	)
	return email, name
}

// Middleware resolves local-first 1D caller identity from optional X-Actor-Email
// (fallback X-Actor, fallback cfg.DefaultEmail, fallback DefaultUserFromEnv()) and
// X-Actor-Name (fallback cfg.DefaultName, fallback DefaultUserFromEnv()) headers,
// and injects Caller into context.
func Middleware(s *store.Store, cfg Config) func(http.Handler) http.Handler {
	defaultEmail := strings.TrimSpace(cfg.DefaultEmail)
	defaultName := strings.TrimSpace(cfg.DefaultName)

	writeErr := cfg.ErrorHandler
	if writeErr == nil {
		writeErr = defaultWriteProblem
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawEmail := firstNonEmpty(
				r.Header.Get("X-Actor-Email"),
				r.Header.Get("X-Actor"),
			)
			email := rawEmail
			name := strings.TrimSpace(r.Header.Get("X-Actor-Name"))
			if email == "" {
				email = defaultEmail
				if name == "" {
					name = defaultName
				}
			}

			caller, err := ResolveLocalUser(r.Context(), s, email, name)
			if err != nil {
				writeErr(w, r, http.StatusInternalServerError, "identity_resolution_failed", "Internal Server Error", "failed to resolve caller identity")
				return
			}

			next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), caller)))
		})
	}
}

// ResolveLocalUser performs the 1D principals + actors JIT upsert using
// source="local" and kind="human". Missing email/name values fall back to
// DefaultUserFromEnv() (when email is omitted) or sanitizeHandle(email).
func ResolveLocalUser(ctx context.Context, st *store.Store, email, name string) (Caller, error) {
	email = strings.TrimSpace(email)
	name = strings.TrimSpace(name)

	if email == "" {
		defEmail, defName := DefaultUserFromEnv()
		email = defEmail
		if name == "" {
			name = defName
		}
	}

	handle := sanitizeHandle(email)
	if name == "" {
		name = handle
	}

	return resolveOrUpsertCaller(ctx, st, "human", email, handle, name)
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
