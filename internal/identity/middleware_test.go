package identity_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "identity_test.db")
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s
}

func clearGitUserEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_EMAIL", "")
	t.Setenv("GIT_AUTHOR_NAME", "")
	t.Setenv("GIT_COMMITTER_EMAIL", "")
	t.Setenv("GIT_COMMITTER_NAME", "")
}

func TestDefaultUserFromEnvAndFallbacks(t *testing.T) {
	t.Run("GIT_AUTHOR overrides GIT_COMMITTER and OS user", func(t *testing.T) {
		clearGitUserEnv(t)
		t.Setenv("GIT_COMMITTER_EMAIL", "committer@example.com")
		t.Setenv("GIT_COMMITTER_NAME", "Committer User")
		t.Setenv("GIT_AUTHOR_EMAIL", "author@example.com")
		t.Setenv("GIT_AUTHOR_NAME", "Author User")

		email, name := identity.DefaultUserFromEnv()
		if email != "author@example.com" || name != "Author User" {
			t.Fatalf("DefaultUserFromEnv = (%q, %q), want (author@example.com, Author User)", email, name)
		}
	})

	t.Run("falls back to GIT_COMMITTER when GIT_AUTHOR is unset", func(t *testing.T) {
		clearGitUserEnv(t)
		t.Setenv("GIT_COMMITTER_EMAIL", "committer@example.com")
		t.Setenv("GIT_COMMITTER_NAME", "Committer User")

		email, name := identity.DefaultUserFromEnv()
		if email != "committer@example.com" || name != "Committer User" {
			t.Fatalf("DefaultUserFromEnv = (%q, %q), want (committer@example.com, Committer User)", email, name)
		}
	})

	t.Run("partial GIT_AUTHOR falls back per-field to GIT_COMMITTER", func(t *testing.T) {
		clearGitUserEnv(t)
		t.Setenv("GIT_AUTHOR_EMAIL", "author@example.com")
		t.Setenv("GIT_COMMITTER_EMAIL", "committer@example.com")
		t.Setenv("GIT_COMMITTER_NAME", "Committer User")

		email, name := identity.DefaultUserFromEnv()
		if email != "author@example.com" || name != "Committer User" {
			t.Fatalf("DefaultUserFromEnv = (%q, %q), want (author@example.com, Committer User)", email, name)
		}
	})

	t.Run("falls back to OS user when Git env vars are unset", func(t *testing.T) {
		clearGitUserEnv(t)

		email, name := identity.DefaultUserFromEnv()
		wantEmail := "local"
		var wantName string
		if u, err := user.Current(); err == nil {
			if uname := strings.TrimSpace(u.Username); uname != "" {
				wantEmail = uname
			}
			wantName = strings.TrimSpace(u.Name)
		}
		if wantName == "" {
			wantName = wantEmail
			if at := strings.IndexByte(wantName, '@'); at > 0 {
				wantName = wantName[:at]
			}
		}

		if email != wantEmail || name != wantName {
			t.Fatalf("DefaultUserFromEnv = (%q, %q), want (%q, %q)", email, name, wantEmail, wantName)
		}
	})
}

func TestLocalDefaultUserAndFastPath(t *testing.T) {
	clearGitUserEnv(t)
	s := openTestStore(t)

	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		DefaultEmail: "alice@example.com",
		DefaultName:  "Alice Local",
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := identity.FromContext(r.Context())
		if !ok {
			t.Fatal("expected caller in context")
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	// Request without X-Actor-* headers falls back to DefaultEmail / DefaultName.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	firstPrincipalID := gotCaller.Principal.ID
	firstActorID := gotCaller.Actor.ID
	if gotCaller.Principal.Source != "local" || gotCaller.Principal.Kind != "human" {
		t.Fatalf("unexpected principal source/kind: %+v", gotCaller.Principal)
	}
	if gotCaller.Principal.Handle != "alice" || gotCaller.Principal.ExternalID != "alice@example.com" {
		t.Fatalf("unexpected principal: %+v", gotCaller.Principal)
	}
	if gotCaller.Actor.Profile != nil || gotCaller.Actor.Handle != "alice" || gotCaller.Actor.DisplayName != "Alice Local" {
		t.Fatalf("unexpected human actor: %+v", gotCaller.Actor)
	}

	// Second identical request should hit fast-path and keep same IDs & updated_at.
	firstUpdatedAt := gotCaller.Actor.UpdatedAt
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second request status = %d, want 200", rec2.Code)
	}
	if gotCaller.Principal.ID != firstPrincipalID || gotCaller.Actor.ID != firstActorID {
		t.Fatalf("expected stable IDs on fast path")
	}
	if gotCaller.Actor.UpdatedAt != firstUpdatedAt {
		t.Fatalf("expected fast-path not to bump updated_at (%d != %d)", gotCaller.Actor.UpdatedAt, firstUpdatedAt)
	}

	// Explicit X-Actor-Email + X-Actor-Name updates display_name while preserving IDs.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req3.Header.Set("X-Actor-Email", "alice@example.com")
	req3.Header.Set("X-Actor-Name", "Alice Updated")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("third request status = %d, want 200", rec3.Code)
	}
	if gotCaller.Principal.ID != firstPrincipalID || gotCaller.Actor.ID != firstActorID {
		t.Fatalf("expected preserved IDs on display name update")
	}
	if gotCaller.Actor.DisplayName != "Alice Updated" {
		t.Fatalf("display_name = %q, want Alice Updated", gotCaller.Actor.DisplayName)
	}
}

func TestMiddlewareFallsBackToGitEnvAndOSUser(t *testing.T) {
	t.Run("Git env vars", func(t *testing.T) {
		clearGitUserEnv(t)
		t.Setenv("GIT_AUTHOR_EMAIL", "ada@example.com")
		t.Setenv("GIT_AUTHOR_NAME", "Ada Lovelace")

		s := openTestStore(t)
		var gotCaller identity.Caller
		mw := identity.Middleware(s, identity.Config{})
		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCaller, _ = identity.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		if gotCaller.Principal.ExternalID != "ada@example.com" || gotCaller.Principal.Handle != "ada" || gotCaller.Principal.Kind != "human" || gotCaller.Principal.Source != "local" {
			t.Fatalf("unexpected principal: %+v", gotCaller.Principal)
		}
		if gotCaller.Actor.Profile != nil || gotCaller.Actor.Handle != "ada" || gotCaller.Actor.DisplayName != "Ada Lovelace" {
			t.Fatalf("unexpected actor: %+v", gotCaller.Actor)
		}
	})

	t.Run("OS user fallback", func(t *testing.T) {
		clearGitUserEnv(t)
		s := openTestStore(t)

		var gotCaller identity.Caller
		mw := identity.Middleware(s, identity.Config{})
		handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCaller, _ = identity.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		wantEmail, wantName := identity.DefaultUserFromEnv()
		if gotCaller.Principal.ExternalID != wantEmail || gotCaller.Principal.Source != "local" || gotCaller.Principal.Kind != "human" {
			t.Fatalf("got principal %+v, want external_id=%q source=local kind=human", gotCaller.Principal, wantEmail)
		}
		if gotCaller.Actor.DisplayName != wantName {
			t.Fatalf("got display_name %q, want %q", gotCaller.Actor.DisplayName, wantName)
		}
	})
}

func TestMiddlewareXActorHeaders(t *testing.T) {
	clearGitUserEnv(t)
	s := openTestStore(t)

	mw := identity.Middleware(s, identity.Config{
		DefaultEmail: "default@example.com",
		DefaultName:  "Default User",
	})

	call := func(headers map[string]string) identity.Caller {
		var out identity.Caller
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out, _ = identity.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call(%v) status = %d, want 200; body=%s", headers, rec.Code, rec.Body.String())
		}
		return out
	}

	// X-Actor-Email + X-Actor-Name
	ada := call(map[string]string{
		"X-Actor-Email": "ada@example.com",
		"X-Actor-Name":  "Ada Lovelace",
	})
	if ada.Principal.Kind != "human" || ada.Principal.ExternalID != "ada@example.com" || ada.Actor.Handle != "ada" || ada.Actor.DisplayName != "Ada Lovelace" || ada.Actor.Profile != nil {
		t.Fatalf("unexpected ada caller: %+v", ada)
	}

	// X-Actor-Email takes precedence over X-Actor
	override := call(map[string]string{
		"X-Actor-Email": "claude@agent.local",
		"X-Actor":       "ignored@example.com",
		"X-Actor-Name":  "Claude",
	})
	if override.Principal.ExternalID != "claude@agent.local" || override.Actor.Handle != "claude" || override.Actor.DisplayName != "Claude" {
		t.Fatalf("unexpected override caller: %+v", override)
	}
	if override.Principal.ID == ada.Principal.ID || override.Actor.ID == ada.Actor.ID {
		t.Fatalf("expected distinct principal & actor IDs for claude vs ada")
	}

	// X-Actor fallback when X-Actor-Email is omitted, and handle fallback when X-Actor-Name is omitted
	bob := call(map[string]string{
		"X-Actor": "bob@example.com",
	})
	if bob.Principal.ExternalID != "bob@example.com" || bob.Actor.Handle != "bob" || bob.Actor.DisplayName != "bob" {
		t.Fatalf("unexpected bob caller (must not inherit DefaultName): %+v", bob)
	}
	if bob.Principal.ID == ada.Principal.ID || bob.Actor.ID == ada.Actor.ID {
		t.Fatalf("expected distinct principal & actor IDs for bob vs ada")
	}
}

func TestResolveLocalUserDirect(t *testing.T) {
	clearGitUserEnv(t)
	s := openTestStore(t)
	ctx := context.Background()

	human, err := identity.ResolveLocalUser(ctx, s, "ada@example.com", "Ada Lovelace")
	if err != nil {
		t.Fatalf("ResolveLocalUser human: %v", err)
	}
	if human.Principal.Source != "local" || human.Principal.Kind != "human" || human.Principal.ExternalID != "ada@example.com" {
		t.Fatalf("unexpected principal: %+v", human.Principal)
	}
	if human.Actor.Profile != nil || human.Actor.Handle != "ada" || human.Actor.DisplayName != "Ada Lovelace" {
		t.Fatalf("unexpected human actor: %+v", human.Actor)
	}

	// Sanitized email handle falls back as display name when name is empty.
	emailOnly, err := identity.ResolveLocalUser(ctx, s, "grace@example.com", "")
	if err != nil {
		t.Fatalf("ResolveLocalUser email only: %v", err)
	}
	if emailOnly.Principal.Kind != "human" || emailOnly.Actor.Handle != "grace" || emailOnly.Actor.DisplayName != "grace" {
		t.Fatalf("unexpected emailOnly actor: %+v", emailOnly)
	}

	// Empty email/name falls back to Git env vars, then OS user.
	t.Setenv("GIT_AUTHOR_EMAIL", "git-author@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Git Author")
	fromAuthor, err := identity.ResolveLocalUser(ctx, s, "", "")
	if err != nil {
		t.Fatalf("ResolveLocalUser from GIT_AUTHOR: %v", err)
	}
	if fromAuthor.Principal.ExternalID != "git-author@example.com" || fromAuthor.Actor.Handle != "git-author" || fromAuthor.Actor.DisplayName != "Git Author" {
		t.Fatalf("unexpected fromAuthor caller: %+v", fromAuthor)
	}

	// Clearing GIT_AUTHOR falls back to GIT_COMMITTER.
	t.Setenv("GIT_AUTHOR_EMAIL", "")
	t.Setenv("GIT_AUTHOR_NAME", "")
	t.Setenv("GIT_COMMITTER_EMAIL", "git-committer@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Git Committer")
	fromCommitter, err := identity.ResolveLocalUser(ctx, s, "", "")
	if err != nil {
		t.Fatalf("ResolveLocalUser from GIT_COMMITTER: %v", err)
	}
	if fromCommitter.Principal.ExternalID != "git-committer@example.com" || fromCommitter.Actor.Handle != "git-committer" || fromCommitter.Actor.DisplayName != "Git Committer" {
		t.Fatalf("unexpected fromCommitter caller: %+v", fromCommitter)
	}
	if fromCommitter.Principal.ID == fromAuthor.Principal.ID || fromCommitter.Actor.ID == fromAuthor.Actor.ID {
		t.Fatalf("expected distinct principal & actor IDs for different emails")
	}

	// Clearing all Git env vars falls back to DefaultUserFromEnv() (OS user / "local").
	clearGitUserEnv(t)
	def, err := identity.ResolveLocalUser(ctx, s, "", "")
	if err != nil {
		t.Fatalf("ResolveLocalUser default: %v", err)
	}
	wantEmail, wantName := identity.DefaultUserFromEnv()
	if def.Principal.ExternalID != wantEmail || def.Actor.DisplayName != wantName {
		t.Fatalf("default = (%q, %q), want (%q, %q)", def.Principal.ExternalID, def.Actor.DisplayName, wantEmail, wantName)
	}
}
