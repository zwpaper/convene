package identity_test

import (
	"context"
	"encoding/json"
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

func TestLocalDefaultActorAndFastPath(t *testing.T) {
	s := openTestStore(t)

	var gotCaller identity.Caller
	mw := identity.Middleware(s, identity.Config{
		DefaultActor:       "alice",
		DefaultDisplayName: "Alice Local",
	})
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := identity.FromContext(r.Context())
		if !ok {
			t.Fatal("expected caller in context")
		}
		gotCaller = c
		w.WriteHeader(http.StatusOK)
	}))

	// Request without X-Actor headers falls back to DefaultActor / DefaultDisplayName.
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
	if gotCaller.Principal.Handle != "alice" || gotCaller.Principal.ExternalID != "alice" {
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

	// Explicit X-Actor-Name updates display_name while preserving IDs.
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req3.Header.Set("X-Actor", "alice")
	req3.Header.Set("X-Actor-Name", "Alice Updated")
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

func TestLocalDefaultActorFallsBackToOSUser(t *testing.T) {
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

	want := identity.DefaultLocalActor()
	if want == "" {
		t.Fatal("DefaultLocalActor returned empty string")
	}
	if gotCaller.Principal.ExternalID != want || gotCaller.Principal.Source != "local" {
		t.Fatalf("got principal %+v, want external_id=%q source=local", gotCaller.Principal, want)
	}
}

func TestLocalWithXActorAndProfile1D(t *testing.T) {
	s := openTestStore(t)

	mw := identity.Middleware(s, identity.Config{
		DefaultActor:       "default-user",
		DefaultDisplayName: "Default User",
	})

	call := func(actor, name, profile string) identity.Caller {
		var out identity.Caller
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out, _ = identity.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		if actor != "" {
			req.Header.Set("X-Actor", actor)
		}
		if name != "" {
			req.Header.Set("X-Actor-Name", name)
		}
		if profile != "" {
			req.Header.Set("X-Actor-Profile", profile)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call(%q, %q, %q) status = %d, want 200; body=%s", actor, name, profile, rec.Code, rec.Body.String())
		}
		return out
	}

	humanCaller := call("zw", "ZW", "")
	agentCaller := call("zw", "ZW", "codex-reviewer")
	claudeCaller := call("", "", "claude")
	bobCaller := call("bob", "", "")

	if humanCaller.Principal.Kind != "human" {
		t.Fatalf("human principal kind = %q, want human", humanCaller.Principal.Kind)
	}
	if humanCaller.Principal.ID == agentCaller.Principal.ID {
		t.Fatalf("expected distinct principal IDs for 1D human vs agent, got %s", humanCaller.Principal.ID)
	}
	if humanCaller.Actor.ID == agentCaller.Actor.ID {
		t.Fatalf("expected distinct actor IDs for human vs agent")
	}
	if agentCaller.Principal.Kind != "agent" {
		t.Fatalf("agent principal kind = %q, want agent", agentCaller.Principal.Kind)
	}
	if agentCaller.Actor.Profile != nil {
		t.Fatalf("expected nil profile in 1D identity, got %v", *agentCaller.Actor.Profile)
	}
	if agentCaller.Actor.Handle != "codex-reviewer" {
		t.Fatalf("agent handle = %q, want codex-reviewer", agentCaller.Actor.Handle)
	}
	if agentCaller.Actor.DisplayName != "codex-reviewer" {
		t.Fatalf("agent display_name = %q, want codex-reviewer", agentCaller.Actor.DisplayName)
	}
	if claudeCaller.Principal.Kind != "agent" || claudeCaller.Actor.Profile != nil || claudeCaller.Actor.Handle != "claude" || claudeCaller.Actor.DisplayName != "claude" {
		t.Fatalf("unexpected claude caller: %+v", claudeCaller)
	}
	if claudeCaller.Principal.ID == humanCaller.Principal.ID || claudeCaller.Actor.ID == humanCaller.Actor.ID {
		t.Fatalf("expected distinct principal & actor IDs for claude vs zw")
	}
	if bobCaller.Principal.ID == humanCaller.Principal.ID {
		t.Fatalf("expected distinct principals for zw vs bob")
	}
	if bobCaller.Principal.Kind != "human" {
		t.Fatalf("bob principal kind = %q, want human", bobCaller.Principal.Kind)
	}
	if bobCaller.Actor.DisplayName != "bob" {
		t.Fatalf("bob display_name = %q, want bob (not DefaultDisplayName)", bobCaller.Actor.DisplayName)
	}
}

func TestActorProfileRejections(t *testing.T) {
	s := openTestStore(t)
	mw := identity.Middleware(s, identity.Config{DefaultActor: "alice"})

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

	t.Run("bad X-Actor-Profile returns 400", func(t *testing.T) {
		badProfiles := []string{
			"",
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
			req.Header["X-Actor-Profile"] = []string{prof}
			rec := httptest.NewRecorder()
			mw(nextOK).ServeHTTP(rec, req)
			assertProblemCode(t, rec, http.StatusBadRequest, "invalid_actor_profile")
		}
	})

	t.Run("multiple X-Actor-Profile headers return 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.Header["X-Actor-Profile"] = []string{"planner", "reviewer"}
		rec := httptest.NewRecorder()
		mw(nextOK).ServeHTTP(rec, req)
		assertProblemCode(t, rec, http.StatusBadRequest, "invalid_actor_profile")
	})
}

func TestResolveLocalCallerDirect(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	human, err := identity.ResolveLocalCaller(ctx, s, "ada", "Ada Lovelace", "")
	if err != nil {
		t.Fatalf("ResolveLocalCaller human: %v", err)
	}
	if human.Principal.Source != "local" || human.Principal.Kind != "human" {
		t.Fatalf("unexpected principal: %+v", human.Principal)
	}
	if human.Actor.Profile != nil || human.Actor.Handle != "ada" || human.Actor.DisplayName != "Ada Lovelace" {
		t.Fatalf("unexpected human actor: %+v", human.Actor)
	}

	agent, err := identity.ResolveLocalCaller(ctx, s, "ada", "Ada Lovelace", "claude")
	if err != nil {
		t.Fatalf("ResolveLocalCaller agent: %v", err)
	}
	if agent.Principal.ID == human.Principal.ID {
		t.Fatalf("expected distinct principal IDs for ada vs claude, got %s", agent.Principal.ID)
	}
	if agent.Actor.ID == human.Actor.ID {
		t.Fatalf("expected distinct actor IDs for human vs agent")
	}
	if agent.Principal.Kind != "agent" {
		t.Fatalf("agent principal kind = %q, want agent", agent.Principal.Kind)
	}
	if agent.Actor.Profile != nil || agent.Actor.Handle != "claude" || agent.Actor.DisplayName != "claude" {
		t.Fatalf("unexpected agent actor: %+v", agent.Actor)
	}

	// Sanitized email handle falls back as display name when displayName is empty.
	emailHuman, err := identity.ResolveLocalCaller(ctx, s, "ada@example.com", "", "")
	if err != nil {
		t.Fatalf("ResolveLocalCaller email human: %v", err)
	}
	if emailHuman.Principal.Kind != "human" || emailHuman.Actor.Handle != "ada" || emailHuman.Actor.DisplayName != "ada" {
		t.Fatalf("unexpected email human actor: %+v", emailHuman)
	}

	// Empty actor falls back to OS user / "local".
	def, err := identity.ResolveLocalCaller(ctx, s, "", "", "")
	if err != nil {
		t.Fatalf("ResolveLocalCaller default: %v", err)
	}
	if def.Principal.ExternalID != identity.DefaultLocalActor() {
		t.Fatalf("default external_id = %q, want %q", def.Principal.ExternalID, identity.DefaultLocalActor())
	}

	// Invalid profile returns validation error.
	if _, err := identity.ResolveLocalCaller(ctx, s, "ada", "Ada", "bad profile"); err == nil {
		t.Fatal("expected error for invalid profile")
	}
}
