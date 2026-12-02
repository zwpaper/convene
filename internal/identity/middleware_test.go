package identity_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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

func TestTailscaleHumanAndFastPath(t *testing.T) {
	s := openTestStore(t)

	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		Tailscale: true,
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := identity.FromContext(r.Context())
		if !ok {
			t.Fatal("expected caller in context")
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "127.0.0.1:41234"
	req.Header.Set("Tailscale-User-Login", "alice@example.com")
	req.Header.Set("Tailscale-User-Name", "Alice Example")
	req.Header.Set("Tailscale-User-Profile-Pic", "https://example.com/alice.png")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	firstPrincipalID := gotCaller.Principal.ID
	firstActorID := gotCaller.Actor.ID
	if gotCaller.Principal.Handle != "alice" || gotCaller.Principal.ExternalID != "alice@example.com" {
		t.Fatalf("unexpected principal: %+v", gotCaller.Principal)
	}
	if gotCaller.Actor.Profile != nil || gotCaller.Actor.Handle != "alice" || gotCaller.Actor.DisplayName != "Alice Example" {
		t.Fatalf("unexpected human actor: %+v", gotCaller.Actor)
	}
	if gotCaller.Actor.AvatarUrl == nil || *gotCaller.Actor.AvatarUrl != "https://example.com/alice.png" {
		t.Fatalf("unexpected avatar: %v", gotCaller.Actor.AvatarUrl)
	}

	// Second identical request should hit fast-path and keep same IDs & updated_at.
	firstUpdatedAt := gotCaller.Actor.UpdatedAt
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req2.RemoteAddr = "[::1]:41235"
	req2.Header.Set("Tailscale-User-Login", "alice@example.com")
	req2.Header.Set("Tailscale-User-Name", "Alice Example")
	req2.Header.Set("Tailscale-User-Profile-Pic", "https://example.com/alice.png")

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

	// Changed display name triggers upsert while preserving IDs.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req3.RemoteAddr = "127.0.0.1:41236"
	req3.Header.Set("Tailscale-User-Login", "alice@example.com")
	req3.Header.Set("Tailscale-User-Name", "Alice Updated")
	req3.Header.Set("Tailscale-User-Profile-Pic", "https://example.com/alice-v2.png")

	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("third request status = %d, want 200", rec3.Code)
	}
	if gotCaller.Principal.ID != firstPrincipalID || gotCaller.Actor.ID != firstActorID {
		t.Fatalf("expected preserved IDs on profile update")
	}
	if gotCaller.Actor.DisplayName != "Alice Updated" {
		t.Fatalf("display_name = %q, want Alice Updated", gotCaller.Actor.DisplayName)
	}
}

func TestTailscaleWithActorProfile2D(t *testing.T) {
	s := openTestStore(t)

	mw := identity.Middleware(s, identity.Config{
		Tailscale: true,
	})

	var humanCaller, agentCaller identity.Caller
	call := func(profile string) identity.Caller {
		var out identity.Caller
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out, _ = identity.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Tailscale-User-Login", "zw@tailnet.ts.net")
		req.Header.Set("Tailscale-User-Name", "ZW")
		if profile != "" {
			req.Header.Set("X-Actor-Profile", profile)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call(%q) status = %d, want 200; body=%s", profile, rec.Code, rec.Body.String())
		}
		return out
	}

	humanCaller = call("")
	agentCaller = call("codex-reviewer")

	if humanCaller.Principal.ID != agentCaller.Principal.ID {
		t.Fatalf("expected shared principal ID, got %s vs %s", humanCaller.Principal.ID, agentCaller.Principal.ID)
	}
	if humanCaller.Actor.ID == agentCaller.Actor.ID {
		t.Fatalf("expected distinct actor IDs for human vs profile")
	}
	if agentCaller.Actor.Profile == nil || *agentCaller.Actor.Profile != "codex-reviewer" {
		t.Fatalf("unexpected profile: %v", agentCaller.Actor.Profile)
	}
	if agentCaller.Actor.Handle != "zw/codex-reviewer" {
		t.Fatalf("agent handle = %q, want zw/codex-reviewer", agentCaller.Actor.Handle)
	}
	if agentCaller.Actor.DisplayName != "codex-reviewer" {
		t.Fatalf("agent display_name = %q, want codex-reviewer", agentCaller.Actor.DisplayName)
	}
}

func TestRFC2047NameDecoding(t *testing.T) {
	s := openTestStore(t)
	mw := identity.Middleware(s, identity.Config{
		Tailscale:      true,
		AllowAnyRemote: true,
	})

	var got identity.Caller
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = identity.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Tailscale-User-Login", "zhangsan@example.com")
	// "张三" encoded as RFC 2047 UTF-8 Base64
	req.Header.Set("Tailscale-User-Name", "=?UTF-8?B?5byg5LiJ?=")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got.Principal.DisplayName != "张三" {
		t.Fatalf("decoded display_name = %q, want 张三", got.Principal.DisplayName)
	}
}

func TestIdentityRejections(t *testing.T) {
	s := openTestStore(t)

	nextOK := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("missing login header returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{Tailscale: true, AllowAnyRemote: true})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("non-loopback remote addr returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{Tailscale: true})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "192.0.2.50:9999"
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("host mismatch returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			Tailscale:      true,
			TailscaleHost:  "convene.tailnet.ts.net",
			AllowAnyRemote: true,
		})
		req := httptest.NewRequest(http.MethodGet, "http://evil.example.com/api/v1/me", nil)
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}

		// Matching host succeeds.
		reqOK := httptest.NewRequest(http.MethodGet, "http://convene.tailnet.ts.net/api/v1/me", nil)
		reqOK.Header.Set("Tailscale-User-Login", "alice@example.com")
		recOK := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("matching host status = %d, want 200", recOK.Code)
		}
	})

	t.Run("bad X-Actor-Profile returns 400", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{Tailscale: true, AllowAnyRemote: true})
		badProfiles := []string{
			" ",
			"agent one",
			"agent\ttwo",
			"agent+plus",
			"agent]bracket",
			"agent\x00ctrl",
			strings.Repeat("a", 65),
		}
		for _, prof := range badProfiles {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			req.Header.Set("Tailscale-User-Login", "alice@example.com")
			req.Header["X-Actor-Profile"] = []string{prof}
			rec := httptest.NewRecorder()
			mw(nextOK).ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("profile %q status = %d, want 400; body=%s", prof, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("empty X-Actor-Profile returns 400", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{Tailscale: true, AllowAnyRemote: true})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		req.Header["X-Actor-Profile"] = []string{""}
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty profile status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestWhoIsHumanAnd2DActorAuth(t *testing.T) {
	s := openTestStore(t)

	var seenRemote string
	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		WhoIs: func(_ context.Context, remoteAddr string) (*identity.WhoIsIdentity, error) {
			seenRemote = remoteAddr
			return &identity.WhoIsIdentity{
				LoginName:     "ada@example.com",
				DisplayName:   "Ada Lovelace",
				ProfilePicURL: "https://example.com/ada.png",
				IsTagged:      false,
			}, nil
		},
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := identity.FromContext(r.Context())
		if !ok {
			t.Fatal("expected caller in context")
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	// Non-loopback tailnet peer IPv4 must be accepted without AllowAnyRemote.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "100.64.0.42:51234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if seenRemote != "100.64.0.42:51234" {
		t.Fatalf("seenRemote = %q, want 100.64.0.42:51234", seenRemote)
	}
	if gotCaller.Principal.Source != "tailscale" || gotCaller.Principal.Kind != "human" {
		t.Fatalf("unexpected principal source/kind: %+v", gotCaller.Principal)
	}
	if gotCaller.Principal.ExternalID != "ada@example.com" || gotCaller.Principal.Handle != "ada" {
		t.Fatalf("unexpected principal identity: %+v", gotCaller.Principal)
	}
	if gotCaller.Actor.Profile != nil || gotCaller.Actor.Handle != "ada" || gotCaller.Actor.DisplayName != "Ada Lovelace" {
		t.Fatalf("unexpected human actor: %+v", gotCaller.Actor)
	}
	if gotCaller.Actor.AvatarUrl == nil || *gotCaller.Actor.AvatarUrl != "https://example.com/ada.png" {
		t.Fatalf("unexpected avatar: %v", gotCaller.Actor.AvatarUrl)
	}
	humanPrincipalID := gotCaller.Principal.ID
	humanActorID := gotCaller.Actor.ID

	// Non-loopback tailnet IPv6 + X-Actor-Profile creates 2D agent actor under same principal.
	reqAgent := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqAgent.RemoteAddr = "[fd7a:115c:a1e0::7]:60001"
	reqAgent.Header.Set("X-Actor-Profile", "claude")
	recAgent := httptest.NewRecorder()
	handler.ServeHTTP(recAgent, reqAgent)
	if recAgent.Code != http.StatusOK {
		t.Fatalf("agent status = %d, want 200; body=%s", recAgent.Code, recAgent.Body.String())
	}
	if seenRemote != "[fd7a:115c:a1e0::7]:60001" {
		t.Fatalf("seenRemote = %q, want [fd7a:115c:a1e0::7]:60001", seenRemote)
	}
	if gotCaller.Principal.ID != humanPrincipalID {
		t.Fatalf("expected shared principal ID %s, got %s", humanPrincipalID, gotCaller.Principal.ID)
	}
	if gotCaller.Actor.ID == humanActorID {
		t.Fatalf("expected distinct actor ID for agent profile")
	}
	if gotCaller.Actor.Profile == nil || *gotCaller.Actor.Profile != "claude" {
		t.Fatalf("unexpected profile: %v", gotCaller.Actor.Profile)
	}
	if gotCaller.Actor.Handle != "ada/claude" || gotCaller.Actor.DisplayName != "claude" {
		t.Fatalf("unexpected agent actor: %+v", gotCaller.Actor)
	}
}

func TestWhoIsIgnoresSpoofedTailscaleHeaders(t *testing.T) {
	s := openTestStore(t)

	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
			return &identity.WhoIsIdentity{
				LoginName:   "real@example.com",
				DisplayName: "Real User",
			}, nil
		},
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCaller, _ = identity.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "100.64.0.10:12345"
	req.Header.Set("Tailscale-User-Login", "evil@example.com")
	req.Header.Set("Tailscale-User-Name", "Evil Spoofer")
	req.Header.Set("Tailscale-User-Profile-Pic", "https://evil.example.com/pic.png")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if gotCaller.Principal.ExternalID != "real@example.com" || gotCaller.Principal.Handle != "real" {
		t.Fatalf("spoofed login leaked into principal: %+v", gotCaller.Principal)
	}
	if gotCaller.Principal.DisplayName != "Real User" {
		t.Fatalf("spoofed display name leaked: %+v", gotCaller.Principal)
	}
	if gotCaller.Actor.AvatarUrl != nil {
		t.Fatalf("spoofed avatar leaked: %v", *gotCaller.Actor.AvatarUrl)
	}
}

func TestWhoIsFallbackDisplayNameWhenEmpty(t *testing.T) {
	s := openTestStore(t)

	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
			return &identity.WhoIsIdentity{
				LoginName: "bob@example.com",
			}, nil
		},
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCaller, _ = identity.FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.RemoteAddr = "100.64.0.11:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if gotCaller.Principal.DisplayName != "bob" || gotCaller.Actor.DisplayName != "bob" {
		t.Fatalf("expected fallback displayName=bob, got principal=%q actor=%q",
			gotCaller.Principal.DisplayName, gotCaller.Actor.DisplayName)
	}
}

func TestWhoIsRejections(t *testing.T) {
	s := openTestStore(t)
	nextOK := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	assertProblemCode := func(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
		t.Helper()
		if rec.Code != wantStatus {
			t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal problem: %v", err)
		}
		if body["code"] != wantCode {
			t.Fatalf("problem code = %v, want %q", body["code"], wantCode)
		}
	}

	t.Run("tagged device returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return &identity.WhoIsIdentity{
					LoginName: "tagged-node@example.com",
					IsTagged:  true,
				}, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "100.64.0.20:1111"
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusUnauthorized, "unauthorized")
	})

	t.Run("whois error returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return nil, errors.New("peer not found")
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "100.64.0.20:1111"
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusUnauthorized, "unauthorized")
	})

	t.Run("nil whois identity returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return nil, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "100.64.0.20:1111"
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusUnauthorized, "unauthorized")
	})

	t.Run("empty login returns 401", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return &identity.WhoIsIdentity{LoginName: "   "}, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "100.64.0.20:1111"
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusUnauthorized, "unauthorized")
	})

	t.Run("invalid X-Actor-Profile returns 400", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return &identity.WhoIsIdentity{LoginName: "ada@example.com"}, nil
			},
		})
		for _, prof := range []string{"", " ", "bad profile", "bad+profile", strings.Repeat("x", 65)} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
			req.RemoteAddr = "100.64.0.20:1111"
			req.Header["X-Actor-Profile"] = []string{prof}
			rec := httptest.NewRecorder()
			mw(nextOK).ServeHTTP(rec, req)
			assertProblemCode(t, rec, http.StatusBadRequest, "invalid_actor_profile")
		}
	})

	t.Run("multiple X-Actor-Profile headers return 400", func(t *testing.T) {
		mw := identity.Middleware(s, identity.Config{
			WhoIs: func(_ context.Context, _ string) (*identity.WhoIsIdentity, error) {
				return &identity.WhoIsIdentity{LoginName: "ada@example.com"}, nil
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.RemoteAddr = "100.64.0.20:1111"
		req.Header["X-Actor-Profile"] = []string{"planner", "reviewer"}
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusBadRequest, "invalid_actor_profile")
	})
}
