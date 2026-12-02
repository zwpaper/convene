package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

const tailscaleSource = "tailscale"

// WhoIsIdentity holds the peer identity returned by a Tailscale WhoIs lookup.
type WhoIsIdentity struct {
	LoginName     string
	DisplayName   string
	ProfilePicURL string
	IsTagged      bool
}

// WhoIsFunc resolves the Tailscale peer identity for an incoming remote address.
type WhoIsFunc func(ctx context.Context, remoteAddr string) (*WhoIsIdentity, error)

// Config configures the identity middleware.
type Config struct {
	// Tailscale enables Tailscale identity header extraction (required in v1 when WhoIs is nil).
	Tailscale bool
	// TailscaleHost, if non-empty, requires r.Host to match this hostname.
	TailscaleHost string
	// AllowAnyRemote disables the loopback-only RemoteAddr check (for tests).
	AllowAnyRemote bool
	// WhoIs, when non-nil, authenticates requests via Tailscale WhoIs lookup (embedded tsnet mode)
	// instead of loopback Tailscale-User-* reverse-proxy headers.
	WhoIs WhoIsFunc
	// ErrorHandler optionally overrides error serialization.
	ErrorHandler func(w http.ResponseWriter, r *http.Request, status int, code, title, detail string)
}

// Middleware authenticates incoming HTTP requests via Tailscale WhoIs (embedded tsnet mode)
// or Tailscale reverse-proxy headers and resolves/upserts the 2D (Principal, Actor) identity
// into request context.
func Middleware(s *store.Store, cfg Config) func(http.Handler) http.Handler {
	decoder := mime.WordDecoder{}

	writeErr := cfg.ErrorHandler
	if writeErr == nil {
		writeErr = defaultWriteProblem
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if cfg.WhoIs != nil {
				who, err := cfg.WhoIs(r.Context(), r.RemoteAddr)
				if err != nil {
					writeErr(w, r, http.StatusUnauthorized, "unauthorized", "Unauthorized", "tailscale whois lookup failed")
					return
				}
				if who == nil {
					writeErr(w, r, http.StatusUnauthorized, "unauthorized", "Unauthorized", "missing tailscale whois identity")
					return
				}
				if who.IsTagged {
					writeErr(w, r, http.StatusUnauthorized, "unauthorized", "Unauthorized", "tagged devices are not permitted")
					return
				}

				login := strings.TrimSpace(who.LoginName)
				if login == "" {
					writeErr(w, r, http.StatusUnauthorized, "unauthorized", "Unauthorized", "missing tailscale login name")
					return
				}

				profilePtr, ok := parseActorProfile(w, r, writeErr)
				if !ok {
					return
				}

				humanHandle := deriveHumanHandle(login)
				displayName := strings.TrimSpace(who.DisplayName)
				if displayName == "" {
					displayName = humanHandle
				}

				var avatarURL *string
				if pic := strings.TrimSpace(who.ProfilePicURL); pic != "" {
					avatarURL = &pic
				}

				caller, err := resolveOrUpsertCaller(r.Context(), s, login, humanHandle, displayName, avatarURL, profilePtr)
				if err != nil {
					writeErr(w, r, http.StatusInternalServerError, "identity_resolution_failed", "Internal Server Error", "failed to resolve caller identity")
					return
				}

				next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), caller)))
				return
			}

			if !cfg.Tailscale {
				writeErr(w, r, http.StatusUnauthorized, "identity_mode_disabled", "Unauthorized", "tailscale identity mode is not enabled")
				return
			}

			if !cfg.AllowAnyRemote && !isLoopbackRemote(r.RemoteAddr) {
				writeErr(w, r, http.StatusUnauthorized, "untrusted_remote", "Unauthorized", "requests must originate from loopback")
				return
			}

			if cfg.TailscaleHost != "" && !strings.EqualFold(strings.TrimSpace(r.Host), strings.TrimSpace(cfg.TailscaleHost)) {
				writeErr(w, r, http.StatusUnauthorized, "host_mismatch", "Unauthorized", "request Host does not match TailscaleHost")
				return
			}

			login := strings.TrimSpace(r.Header.Get("Tailscale-User-Login"))
			if login == "" {
				writeErr(w, r, http.StatusUnauthorized, "unauthorized", "Unauthorized", "missing Tailscale-User-Login header")
				return
			}

			profilePtr, ok := parseActorProfile(w, r, writeErr)
			if !ok {
				return
			}

			humanHandle := deriveHumanHandle(login)

			rawName := r.Header.Get("Tailscale-User-Name")
			displayName := decodeHeaderWord(&decoder, rawName)
			if displayName == "" {
				displayName = humanHandle
			}

			var avatarURL *string
			if pic := strings.TrimSpace(r.Header.Get("Tailscale-User-Profile-Pic")); pic != "" {
				avatarURL = &pic
			}

			caller, err := resolveOrUpsertCaller(r.Context(), s, login, humanHandle, displayName, avatarURL, profilePtr)
			if err != nil {
				writeErr(w, r, http.StatusInternalServerError, "identity_resolution_failed", "Internal Server Error", "failed to resolve caller identity")
				return
			}

			next.ServeHTTP(w, r.WithContext(WithCaller(r.Context(), caller)))
		})
	}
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

func deriveHumanHandle(login string) string {
	if at := strings.IndexByte(login, '@'); at > 0 {
		return login[:at]
	}
	return login
}

func resolveOrUpsertCaller(
	ctx context.Context,
	s *store.Store,
	login string,
	humanHandle string,
	principalDisplayName string,
	avatarURL *string,
	profilePtr *string,
) (Caller, error) {
	actorHandle := humanHandle
	actorDisplayName := principalDisplayName
	actorAvatar := avatarURL
	if profilePtr != nil {
		actorHandle = humanHandle + "/" + *profilePtr
		actorDisplayName = *profilePtr
		actorAvatar = nil
	}

	rq := s.ReadQueries()
	principal, pErr := rq.GetPrincipalByExternal(ctx, sqlcgen.GetPrincipalByExternalParams{
		Source:     tailscaleSource,
		ExternalID: login,
	})
	if pErr == nil && principalMatches(principal, humanHandle, principalDisplayName, avatarURL) {
		actor, aErr := rq.GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
			PrincipalID: principal.ID,
			Profile:     profilePtr,
		})
		if aErr == nil && actorMatches(actor, actorHandle, actorDisplayName, actorAvatar) {
			return Caller{Principal: principal, Actor: actor}, nil
		}
	}

	var result Caller
	now := time.Now().UnixMilli()
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.GetPrincipalByExternal(ctx, sqlcgen.GetPrincipalByExternalParams{
			Source:     tailscaleSource,
			ExternalID: login,
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) || !principalMatches(p, humanHandle, principalDisplayName, avatarURL) {
			pid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			p, err = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
				ID:          pid,
				Kind:        "human",
				Source:      tailscaleSource,
				ExternalID:  login,
				Handle:      humanHandle,
				DisplayName: principalDisplayName,
				AvatarUrl:   avatarURL,
				CreatedAt:   now,
				UpdatedAt:   now,
			})
			if err != nil {
				return err
			}
		}

		a, err := q.GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
			PrincipalID: p.ID,
			Profile:     profilePtr,
		})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) || !actorMatches(a, actorHandle, actorDisplayName, actorAvatar) {
			aid, idErr := store.NewUUIDv7()
			if idErr != nil {
				return idErr
			}
			a, err = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
				ID:          aid,
				PrincipalID: p.ID,
				Profile:     profilePtr,
				Handle:      actorHandle,
				DisplayName: actorDisplayName,
				AvatarUrl:   actorAvatar,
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

func principalMatches(p sqlcgen.Principal, handle, displayName string, avatar *string) bool {
	return p.Kind == "human" &&
		p.Handle == handle &&
		p.DisplayName == displayName &&
		ptrStrEqual(p.AvatarUrl, avatar)
}

func actorMatches(a sqlcgen.Actor, handle, displayName string, avatar *string) bool {
	return a.Handle == handle &&
		a.DisplayName == displayName &&
		ptrStrEqual(a.AvatarUrl, avatar)
}

func ptrStrEqual(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func decodeHeaderWord(dec *mime.WordDecoder, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	decoded, err := dec.DecodeHeader(trimmed)
	if err != nil {
		return trimmed
	}
	return strings.TrimSpace(decoded)
}

func isLoopbackRemote(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = strings.TrimPrefix(host, "[")
		host = strings.TrimSuffix(host, "]")
	}
	if idx := strings.IndexByte(host, '%'); idx != -1 {
		host = host[:idx]
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
