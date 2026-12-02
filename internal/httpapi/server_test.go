package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

type testEnv struct {
	t      *testing.T
	store  *store.Store
	broker *broker.Broker
	svc    *service.Service
	server *httptest.Server
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "e2e.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		t.Fatalf("store.Migrate: %v", err)
	}

	brk := broker.New()
	svc := service.New(st, brk)
	api := httpapi.NewServer(st, svc, identity.Config{
		DefaultActor:       "local-default",
		DefaultDisplayName: "Local Default",
	})
	ts := httptest.NewServer(api)

	t.Cleanup(func() {
		ts.Close()
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	return &testEnv{
		t:      t,
		store:  st,
		broker: brk,
		svc:    svc,
		server: ts,
	}
}

type actorHeaders struct {
	Login   string
	Name    string
	Profile string
	Avatar  string
}

func (e *testEnv) do(method, path string, actor *actorHeaders, body any, extraHeaders map[string]string) *http.Response {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				e.t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}

	req, err := http.NewRequest(method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatalf("NewRequest(%s, %s): %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor != nil {
		if actor.Login != "" {
			req.Header.Set("X-Actor", actor.Login)
		}
		if actor.Name != "" {
			req.Header.Set("X-Actor-Name", actor.Name)
		}
		if actor.Profile != "" {
			req.Header.Set("X-Actor-Profile", actor.Profile)
		}
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("Do(%s, %s): %v", method, path, err)
	}
	return resp
}

func decodeBody(t *testing.T, resp *http.Response, dst any) []byte {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if dst != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("unmarshal body (%s): %v", string(raw), err)
		}
	}
	return raw
}

func TestE2EHealthzAnd1DIdentity(t *testing.T) {
	env := newTestEnv(t)

	// Unauthenticated /healthz succeeds.
	resp := env.do(http.MethodGet, "/healthz", nil, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", resp.StatusCode)
	}
	_ = resp.Body.Close()

	// Default local actor on /api/v1/me without headers -> 200 zero-friction access.
	defResp := env.do(http.MethodGet, "/api/v1/me", nil, nil, nil)
	if defResp.StatusCode != http.StatusOK {
		t.Fatalf("default /me status = %d, want 200", defResp.StatusCode)
	}
	var meDefault map[string]any
	decodeBody(t, defResp, &meDefault)
	if meDefault["actor"].(map[string]any)["handle"] != "local-default" {
		t.Fatalf("unexpected default actor: %+v", meDefault["actor"])
	}

	// Invalid/empty X-Actor-Profile -> 400 RFC 9457 problem+json.
	badProf := env.do(http.MethodGet, "/api/v1/me", nil, nil, map[string]string{"X-Actor-Profile": ""})
	if badProf.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty X-Actor-Profile /me status = %d, want 400", badProf.StatusCode)
	}
	if ct := badProf.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	var prob map[string]any
	decodeBody(t, badProf, &prob)
	if prob["code"] != "invalid_actor_profile" || prob["request_id"] == "" {
		t.Fatalf("unexpected problem payload: %+v", prob)
	}

	// Human identity + agent identity have distinct principals and actors, NO "can" field.
	human := &actorHeaders{Login: "alice", Name: "Alice"}
	agent := &actorHeaders{Login: "alice", Name: "Alice", Profile: "coder-1"}

	var meHuman, meAgent map[string]any
	respH := env.do(http.MethodGet, "/api/v1/me", human, nil, nil)
	if respH.StatusCode != http.StatusOK {
		t.Fatalf("human /me status = %d", respH.StatusCode)
	}
	decodeBody(t, respH, &meHuman)
	if _, hasCan := meHuman["can"]; hasCan {
		t.Fatalf("/me must NOT include 'can' field")
	}

	respA := env.do(http.MethodGet, "/api/v1/me", agent, nil, nil)
	if respA.StatusCode != http.StatusOK {
		t.Fatalf("agent /me status = %d", respA.StatusCode)
	}
	decodeBody(t, respA, &meAgent)

	pH := meHuman["principal"].(map[string]any)
	aH := meHuman["actor"].(map[string]any)
	pA := meAgent["principal"].(map[string]any)
	aA := meAgent["actor"].(map[string]any)

	if pH["id"] == pA["id"] {
		t.Fatalf("expected distinct principal IDs for 1D human vs agent, got %v", pH["id"])
	}
	if pH["kind"] != "human" || pA["kind"] != "agent" {
		t.Fatalf("unexpected principal kinds: human=%v agent=%v", pH["kind"], pA["kind"])
	}
	if aH["id"] == aA["id"] {
		t.Fatalf("expected distinct actor IDs")
	}
	if aA["profile"] != nil || aA["handle"] != "coder-1" || aA["display_name"] != "coder-1" {
		t.Fatalf("unexpected agent actor: %+v", aA)
	}

	// /api/v1/actors returns default, human, and agent actors.
	respActors := env.do(http.MethodGet, "/api/v1/actors", human, nil, nil)
	if respActors.StatusCode != http.StatusOK {
		t.Fatalf("/actors status = %d", respActors.StatusCode)
	}
	var actorsRes struct {
		Actors []map[string]any `json:"actors"`
	}
	decodeBody(t, respActors, &actorsRes)
	if len(actorsRes.Actors) != 3 {
		t.Fatalf("expected 3 actors, got %d", len(actorsRes.Actors))
	}
}

func TestE2EOCCSelfHealAndTaskLifecycle(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}
	agent := &actorHeaders{Login: "alice@example.com", Name: "Alice", Profile: "worker"}

	// Fetch actor IDs via /me.
	var meAlice, meAgent struct {
		Actor struct {
			ID string `json:"id"`
		} `json:"actor"`
	}
	decodeBody(t, env.do(http.MethodGet, "/api/v1/me", alice, nil, nil), &meAlice)
	decodeBody(t, env.do(http.MethodGet, "/api/v1/me", agent, nil, nil), &meAgent)

	// Create project.
	projResp := env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key":         "CONV",
		"name":        "Convene",
		"description": "Tracker",
	}, nil)
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d", projResp.StatusCode)
	}
	var proj map[string]any
	decodeBody(t, projResp, &proj)
	projID := proj["id"].(string)

	// Duplicate project key -> 409.
	dupProj := env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key":  "CONV",
		"name": "Dup",
	}, nil)
	if dupProj.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate project status = %d, want 409", dupProj.StatusCode)
	}
	_ = dupProj.Body.Close()

	// Create task with spoofed created_by/updated_by/actor_id (server MUST ignore them).
	createResp := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id":  projID,
		"title":       "Build Phase 2",
		"description": "Implement HTTP API",
		"priority":    1,
		"created_by":  "spoofed-actor",
		"updated_by":  "spoofed-actor",
		"actor_id":    "spoofed-actor",
	}, nil)
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create task status = %d", createResp.StatusCode)
	}
	if etag := createResp.Header.Get("ETag"); etag != `"v1"` {
		t.Fatalf("create ETag = %q, want \"v1\"", etag)
	}
	var task service.TaskView
	decodeBody(t, createResp, &task)
	if task.CreatedBy != meAlice.Actor.ID || task.UpdatedBy != meAlice.Actor.ID {
		t.Fatalf("spoofed actor trusted! created_by=%s updated_by=%s want=%s", task.CreatedBy, task.UpdatedBy, meAlice.Actor.ID)
	}
	if task.ReadableID != "TASK-1" {
		t.Fatalf("readable_id = %q, want TASK-1", task.ReadableID)
	}

	// Dual ID lookup + If-None-Match -> 304.
	for _, ref := range []string{task.ID, "TASK-1", "task-1", "%231"} {
		r304 := env.do(http.MethodGet, "/api/v1/tasks/"+ref, alice, nil, map[string]string{
			"If-None-Match": `"v1"`,
		})
		if r304.StatusCode != http.StatusNotModified {
			t.Fatalf("GET %s with If-None-Match status = %d, want 304", ref, r304.StatusCode)
		}
		_ = r304.Body.Close()
	}

	// Missing If-Match -> 428 Precondition Required.
	r428 := env.do(http.MethodPatch, "/api/v1/tasks/TASK-1", agent, map[string]any{
		"title": "No If-Match",
	}, nil)
	if r428.StatusCode != http.StatusPreconditionRequired {
		t.Fatalf("PATCH without If-Match status = %d, want 428", r428.StatusCode)
	}
	_ = r428.Body.Close()

	// Alice advances version to v2 via assign shortcut.
	rAssign := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/assign", alice, map[string]any{
		"assignee_id": meAgent.Actor.ID,
	}, map[string]string{"If-Match": `"v1"`})
	if rAssign.StatusCode != http.StatusOK {
		t.Fatalf("assign status = %d", rAssign.StatusCode)
	}
	decodeBody(t, rAssign, &task)
	if task.Version != 2 || task.AssigneeID == nil || *task.AssigneeID != meAgent.Actor.ID {
		t.Fatalf("unexpected task after assign: %+v", task)
	}

	// Agent attempts PATCH with stale v1 -> 412 with current snapshot.
	r412 := env.do(http.MethodPatch, "/api/v1/tasks/TASK-1", agent, map[string]any{
		"status": "in_progress",
	}, map[string]string{"If-Match": `"v1"`})
	if r412.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale PATCH status = %d, want 412", r412.StatusCode)
	}
	var conflictProb httpapi.Problem
	decodeBody(t, r412, &conflictProb)
	if conflictProb.Code != "version_conflict" || conflictProb.Current == nil || conflictProb.Current.Version != 2 {
		t.Fatalf("expected 412 current snapshot v2, got %+v", conflictProb)
	}

	// Agent self-heals using current.version -> succeeds with v3!
	rHeal := env.do(http.MethodPatch, "/api/v1/tasks/TASK-1", agent, map[string]any{
		"status": "in_progress",
	}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, conflictProb.Current.Version)})
	if rHeal.StatusCode != http.StatusOK {
		t.Fatalf("self-heal PATCH status = %d", rHeal.StatusCode)
	}
	decodeBody(t, rHeal, &task)
	if task.Version != 3 || task.Status != "in_progress" {
		t.Fatalf("unexpected task after heal: %+v", task)
	}

	// Query assignee_me=true as agent finds TASK-1.
	rQueryMe := env.do(http.MethodPost, "/api/v1/tasks/query", agent, map[string]any{
		"assignee_me": true,
	}, nil)
	if rQueryMe.StatusCode != http.StatusOK {
		t.Fatalf("query assignee_me status = %d", rQueryMe.StatusCode)
	}
	var qRes service.TaskQueryResult
	decodeBody(t, rQueryMe, &qRes)
	if len(qRes.Tasks) != 1 || qRes.Tasks[0].ID != task.ID {
		t.Fatalf("assignee_me query returned %+v", qRes.Tasks)
	}

	// Complete & Reopen verify completed_at lifecycle.
	rComp := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/complete", agent, map[string]any{}, map[string]string{
		"If-Match": `"v3"`,
	})
	if rComp.StatusCode != http.StatusOK {
		t.Fatalf("complete status = %d", rComp.StatusCode)
	}
	decodeBody(t, rComp, &task)
	if task.Status != "done" || task.CompletedAt == nil || task.Version != 4 {
		t.Fatalf("unexpected completed task: %+v", task)
	}

	rReopen := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/reopen", alice, map[string]any{}, map[string]string{
		"If-Match": `"v4"`,
	})
	if rReopen.StatusCode != http.StatusOK {
		t.Fatalf("reopen status = %d", rReopen.StatusCode)
	}
	decodeBody(t, rReopen, &task)
	if task.Status != "todo" || task.CompletedAt != nil || task.Version != 5 {
		t.Fatalf("unexpected reopened task: %+v", task)
	}

	// Unassign via /unassign shortcut.
	rUnassign := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/unassign", alice, map[string]any{}, map[string]string{
		"If-Match": `"v5"`,
	})
	if rUnassign.StatusCode != http.StatusOK {
		t.Fatalf("unassign status = %d", rUnassign.StatusCode)
	}
	decodeBody(t, rUnassign, &task)
	if task.AssigneeID != nil || task.Version != 6 {
		t.Fatalf("unexpected unassigned task: %+v", task)
	}

	// Soft delete task -> subsequent GET returns 404.
	rDel := env.do(http.MethodDelete, "/api/v1/tasks/TASK-1", alice, nil, map[string]string{
		"If-Match": `"v6"`,
	})
	if rDel.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d", rDel.StatusCode)
	}
	_ = rDel.Body.Close()

	rAfterDel := env.do(http.MethodGet, "/api/v1/tasks/TASK-1", alice, nil, nil)
	if rAfterDel.StatusCode != http.StatusNotFound {
		t.Fatalf("GET after soft delete = %d, want 404", rAfterDel.StatusCode)
	}
	_ = rAfterDel.Body.Close()
}

func TestE2EIdempotencyKeyAndHashMismatch(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}
	bob := &actorHeaders{Login: "bob@example.com", Name: "Bob"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "IDEM", "name": "Idempotency",
	}, nil), &proj)

	payload1 := map[string]any{"project_id": proj.ID, "title": "First task"}
	r1 := env.do(http.MethodPost, "/api/v1/tasks", alice, payload1, map[string]string{
		"Idempotency-Key": "key-123",
	})
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("first create status = %d", r1.StatusCode)
	}
	var t1 service.TaskView
	decodeBody(t, r1, &t1)

	// Replay with exact same payload returns same task and does NOT increment task number.
	r2 := env.do(http.MethodPost, "/api/v1/tasks", alice, payload1, map[string]string{
		"Idempotency-Key": "key-123",
	})
	if r2.StatusCode != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201", r2.StatusCode)
	}
	var t2 service.TaskView
	decodeBody(t, r2, &t2)
	if t2.ID != t1.ID || t2.Number != t1.Number {
		t.Fatalf("replay returned different task: %+v vs %+v", t2, t1)
	}

	// Reuse same Idempotency-Key with different payload -> 422.
	payloadDiff := map[string]any{"project_id": proj.ID, "title": "Different task"}
	r422 := env.do(http.MethodPost, "/api/v1/tasks", alice, payloadDiff, map[string]string{
		"Idempotency-Key": "key-123",
	})
	if r422.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("hash mismatch status = %d, want 422", r422.StatusCode)
	}
	_ = r422.Body.Close()

	// Different actor using same Idempotency-Key succeeds independently.
	rBob := env.do(http.MethodPost, "/api/v1/tasks", bob, payloadDiff, map[string]string{
		"Idempotency-Key": "key-123",
	})
	if rBob.StatusCode != http.StatusCreated {
		t.Fatalf("different actor same key status = %d, want 201", rBob.StatusCode)
	}
	var tBob service.TaskView
	decodeBody(t, rBob, &tBob)
	if tBob.ID == t1.ID || tBob.Number != t1.Number+1 {
		t.Fatalf("expected new task for bob, got %+v", tBob)
	}
}

func TestE2EDependenciesCycleBlockedAndMoveRebalance(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "DEP", "name": "Deps",
	}, nil), &proj)

	createTask := func(title string) service.TaskView {
		var tv service.TaskView
		r := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
			"project_id": proj.ID,
			"title":      title,
		}, nil)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("createTask(%q) = %d", title, r.StatusCode)
		}
		decodeBody(t, r, &tv)
		return tv
	}

	tA := createTask("Task A")
	tB := createTask("Task B")
	tC := createTask("Task C")

	// A depends on B; B depends on C.
	rAB := env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/dependencies", alice, map[string]any{
		"depends_on": tB.ReadableID,
	}, nil)
	if rAB.StatusCode != http.StatusCreated {
		t.Fatalf("add dep A->B status = %d", rAB.StatusCode)
	}
	_ = rAB.Body.Close()

	rBC := env.do(http.MethodPost, "/api/v1/tasks/"+tB.ReadableID+"/dependencies", alice, map[string]any{
		"depends_on": tC.ReadableID,
	}, nil)
	if rBC.StatusCode != http.StatusCreated {
		t.Fatalf("add dep B->C status = %d", rBC.StatusCode)
	}
	_ = rBC.Body.Close()

	// Adding C -> A creates cycle -> 422 dependency_cycle.
	rCycle := env.do(http.MethodPost, "/api/v1/tasks/"+tC.ReadableID+"/dependencies", alice, map[string]any{
		"depends_on": tA.ReadableID,
	}, nil)
	if rCycle.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("cycle status = %d, want 422", rCycle.StatusCode)
	}
	var cycleProb httpapi.Problem
	decodeBody(t, rCycle, &cycleProb)
	if cycleProb.Code != "dependency_cycle" {
		t.Fatalf("cycle code = %q, want dependency_cycle", cycleProb.Code)
	}

	// Query blocked: true returns A and B; blocked: false returns C.
	var blockedRes, unblockedRes service.TaskQueryResult
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id": proj.ID,
		"blocked":    true,
		"sort":       "number:asc",
	}, nil), &blockedRes)
	if len(blockedRes.Tasks) != 2 || blockedRes.Tasks[0].ID != tA.ID || blockedRes.Tasks[1].ID != tB.ID {
		t.Fatalf("unexpected blocked tasks: %+v", blockedRes.Tasks)
	}

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id": proj.ID,
		"blocked":    false,
	}, nil), &unblockedRes)
	if len(unblockedRes.Tasks) != 1 || unblockedRes.Tasks[0].ID != tC.ID {
		t.Fatalf("unexpected unblocked tasks: %+v", unblockedRes.Tasks)
	}

	// Complete C -> B becomes unblocked (only A remains blocked).
	rCompC := env.do(http.MethodPost, "/api/v1/tasks/"+tC.ReadableID+"/complete", alice, map[string]any{}, map[string]string{
		"If-Match": `"v1"`,
	})
	if rCompC.StatusCode != http.StatusOK {
		t.Fatalf("complete C status = %d", rCompC.StatusCode)
	}
	_ = rCompC.Body.Close()

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id": proj.ID,
		"blocked":    true,
	}, nil), &blockedRes)
	if len(blockedRes.Tasks) != 1 || blockedRes.Tasks[0].ID != tA.ID {
		t.Fatalf("expected only A blocked after C done, got %+v", blockedRes.Tasks)
	}

	// Test MoveTask fractional indexing + lazy rebalance when spacing < 0.01.
	// Create two todo tasks: t1 (pos 1.0), t2 (pos 2.0), plus tMove (pos 3.0).
	t1 := createTask("Order 1")
	t2 := createTask("Order 2")
	tMove := createTask("Mover")

	// Repeatedly insert between t1 and the next item (halving 1.0 -> 0.5 -> 0.25 -> ... < 0.01).
	// Move tMove between t1 and t2, then move t2 between t1 and tMove, etc.
	verMove := tMove.Version
	ver2 := t2.Version
	for i := range 8 {
		if i%2 == 0 {
			r := env.do(http.MethodPost, "/api/v1/tasks/"+tMove.ReadableID+"/move", alice, map[string]any{
				"after": t1.ReadableID,
			}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, verMove)})
			if r.StatusCode != http.StatusOK {
				t.Fatalf("move iter %d status = %d", i, r.StatusCode)
			}
			var mv service.TaskView
			decodeBody(t, r, &mv)
			verMove = mv.Version
		} else {
			r := env.do(http.MethodPost, "/api/v1/tasks/"+t2.ReadableID+"/move", alice, map[string]any{
				"after": t1.ReadableID,
			}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, ver2)})
			if r.StatusCode != http.StatusOK {
				t.Fatalf("move iter %d status = %d", i, r.StatusCode)
			}
			var mv service.TaskView
			decodeBody(t, r, &mv)
			ver2 = mv.Version
		}
	}

	// Verify positions remain strictly ordered after lazy rebalance.
	var ordered service.TaskQueryResult
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id": proj.ID,
		"statuses":   []string{"todo"},
		"sort":       "position:asc",
	}, nil), &ordered)
	for i := 1; i < len(ordered.Tasks); i++ {
		if ordered.Tasks[i].Position <= ordered.Tasks[i-1].Position {
			t.Fatalf("positions not strictly increasing after rebalance: %v <= %v",
				ordered.Tasks[i].Position, ordered.Tasks[i-1].Position)
		}
	}
}

func TestE2ECommentsLabelsExternalRefsAndConcurrentWait(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}
	reviewer := &actorHeaders{Login: "alice@example.com", Name: "Alice", Profile: "reviewer"}

	var meReviewer struct {
		Actor struct {
			ID string `json:"id"`
		} `json:"actor"`
	}
	decodeBody(t, env.do(http.MethodGet, "/api/v1/me", reviewer, nil, nil), &meReviewer)

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "WAIT", "name": "Wait Project",
	}, nil), &proj)

	var task service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Review PR #42",
	}, nil), &task)

	// Labels & External Refs + include=...
	rLbl := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/labels", alice, map[string]any{
		"labels": []string{"backend", "urgent"},
	}, nil)
	if rLbl.StatusCode != http.StatusOK {
		t.Fatalf("add labels status = %d", rLbl.StatusCode)
	}
	_ = rLbl.Body.Close()

	rExt := env.do(http.MethodPost, "/api/v1/external-refs", alice, map[string]any{
		"entity_type":  "task",
		"entity_id":    "TASK-1",
		"provider":     "github",
		"external_id":  "org/repo#42",
		"external_url": "https://github.com/org/repo/pull/42",
		"metadata":     map[string]any{"pr": 42},
	}, nil)
	if rExt.StatusCode != http.StatusOK {
		t.Fatalf("upsert external ref status = %d", rExt.StatusCode)
	}
	_ = rExt.Body.Close()

	rLookup := env.do(http.MethodPost, "/api/v1/external-refs/lookup", alice, map[string]any{
		"provider":    "github",
		"external_id": "org/repo#42",
		"entity_type": "task",
	}, nil)
	if rLookup.StatusCode != http.StatusOK {
		t.Fatalf("lookup external ref status = %d", rLookup.StatusCode)
	}
	var lookedUp map[string]any
	decodeBody(t, rLookup, &lookedUp)
	if lookedUp["entity_id"] != task.ID {
		t.Fatalf("lookup entity_id = %v, want %s", lookedUp["entity_id"], task.ID)
	}

	// GET with includes returns labels and external_refs.
	var enriched service.TaskView
	decodeBody(t, env.do(http.MethodGet, "/api/v1/tasks/TASK-1?include=labels,external_refs", alice, nil, nil), &enriched)
	if len(enriched.Labels) != 2 || len(enriched.ExternalRefs) != 1 {
		t.Fatalf("expected 2 labels and 1 external_ref, got labels=%d refs=%d", len(enriched.Labels), len(enriched.ExternalRefs))
	}

	// Find latest event ID so /wait sees nothing yet.
	var evList struct {
		Events []struct {
			ID int64 `json:"id"`
		} `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/TASK-1/events/query", alice, map[string]any{
		"after": 0,
	}, nil), &evList)
	if len(evList.Events) == 0 {
		t.Fatal("expected at least 1 event before wait")
	}
	lastEventID := evList.Events[len(evList.Events)-1].ID

	// Short /wait timeout returns reason="timeout" and empty events.
	var timeoutRes service.WaitResult
	rTimeout := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/wait", alice, map[string]any{
		"after":      lastEventID,
		"timeout_ms": 60,
	}, nil)
	if rTimeout.StatusCode != http.StatusOK {
		t.Fatalf("wait timeout status = %d", rTimeout.StatusCode)
	}
	decodeBody(t, rTimeout, &timeoutRes)
	if timeoutRes.Reason != "timeout" || len(timeoutRes.Events) != 0 {
		t.Fatalf("unexpected wait timeout result: %+v", timeoutRes)
	}

	// Concurrent /wait wakes immediately when reviewer posts a comment.
	waitDone := make(chan service.WaitResult, 1)
	go func() {
		rWait := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/wait", alice, map[string]any{
			"after":      lastEventID,
			"timeout_ms": 5000,
		}, nil)
		if rWait.StatusCode != http.StatusOK {
			t.Errorf("concurrent wait status = %d", rWait.StatusCode)
			_ = rWait.Body.Close()
			return
		}
		var wr service.WaitResult
		decodeBody(t, rWait, &wr)
		waitDone <- wr
	}()

	time.Sleep(40 * time.Millisecond)

	// Reviewer posts comment (with spoofed actor_id in body that must be ignored).
	rComment := env.do(http.MethodPost, "/api/v1/tasks/TASK-1/comments", reviewer, map[string]any{
		"body":     "Looks good to me!",
		"actor_id": "evil-spoof",
	}, nil)
	if rComment.StatusCode != http.StatusCreated {
		t.Fatalf("comment status = %d", rComment.StatusCode)
	}
	var commentEv map[string]any
	decodeBody(t, rComment, &commentEv)
	if commentEv["actor_id"] != meReviewer.Actor.ID {
		t.Fatalf("comment actor_id = %v, want %s", commentEv["actor_id"], meReviewer.Actor.ID)
	}

	select {
	case wr := <-waitDone:
		if wr.Reason != "event" || len(wr.Events) != 1 || wr.Events[0].Type != "comment.created" {
			t.Fatalf("unexpected wait wake result: %+v", wr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for concurrent /wait to wake on comment")
	}
}

func TestV11HealthzUnhealthyAndAccessLogs(t *testing.T) {
	var logBuf bytes.Buffer
	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() {
		slog.SetDefault(origLogger)
	})

	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var me struct {
		Actor struct {
			ID string `json:"id"`
		} `json:"actor"`
	}
	decodeBody(t, env.do(http.MethodGet, "/api/v1/me", alice, nil, nil), &me)

	// Access log should contain request_id, method, path, status, duration_ms, and actor_id.
	var logged bool
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal access log %q: %v", line, err)
		}
		if rec["path"] == "/api/v1/me" && rec["method"] == "GET" && rec["status"] == float64(200) && rec["actor_id"] == me.Actor.ID {
			if rec["request_id"] == "" {
				t.Fatalf("expected non-empty request_id in log: %+v", rec)
			}
			if _, ok := rec["duration_ms"]; !ok {
				t.Fatalf("expected duration_ms in log: %+v", rec)
			}
			logged = true
		}
	}
	if !logged {
		t.Fatalf("expected structured access log for /api/v1/me, got:\n%s", logBuf.String())
	}

	// Healthy /healthz -> 200 {"status":"ok"}.
	rOK := env.do(http.MethodGet, "/healthz", nil, nil, nil)
	if rOK.StatusCode != http.StatusOK {
		t.Fatalf("healthy /healthz = %d, want 200", rOK.StatusCode)
	}
	var hz map[string]string
	decodeBody(t, rOK, &hz)
	if hz["status"] != "ok" {
		t.Fatalf("healthy /healthz body = %+v", hz)
	}

	// Close underlying store DB -> /healthz returns 503 {"status":"unavailable"}.
	if err := env.store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	rFail := env.do(http.MethodGet, "/healthz", nil, nil, nil)
	if rFail.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy /healthz = %d, want 503", rFail.StatusCode)
	}
	decodeBody(t, rFail, &hz)
	if hz["status"] != "unavailable" {
		t.Fatalf("unhealthy /healthz body = %+v", hz)
	}
}

func TestV11TaskUnblockedEventAndWaitWakeup(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "UNBLK", "name": "Unblock",
	}, nil), &proj)

	createTask := func(title string) service.TaskView {
		var tv service.TaskView
		r := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
			"project_id": proj.ID, "title": title,
		}, nil)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("createTask(%q) = %d", title, r.StatusCode)
		}
		decodeBody(t, r, &tv)
		return tv
	}

	// 1) Multi-blocker: A depends on B and C. Completing B does NOT unblock A; completing C wakes /wait on A with task.unblocked.
	tA := createTask("Task A")
	tB := createTask("Task B")
	tC := createTask("Task C")

	env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tB.ReadableID}, nil).Body.Close()
	env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tC.ReadableID}, nil).Body.Close()

	// Find last event ID on A.
	var evA struct {
		Events []struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evA)
	afterA := evA.Events[len(evA.Events)-1].ID

	// Complete B: A is still blocked by C -> no task.unblocked event yet.
	rCompB := env.do(http.MethodPost, "/api/v1/tasks/"+tB.ReadableID+"/complete", alice, map[string]any{}, map[string]string{"If-Match": `"v1"`})
	if rCompB.StatusCode != http.StatusOK {
		t.Fatalf("complete B status = %d", rCompB.StatusCode)
	}
	rCompB.Body.Close()

	var evAfterB struct {
		Events []struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/events/query", alice, map[string]any{"after": afterA}, nil), &evAfterB)
	if len(evAfterB.Events) != 0 {
		t.Fatalf("expected no unblocked event while C still open, got %+v", evAfterB.Events)
	}

	// Start concurrent /wait on A, then complete C -> wakes /wait with task.unblocked!
	waitCh := make(chan service.WaitResult, 1)
	go func() {
		r := env.do(http.MethodPost, "/api/v1/tasks/"+tA.ReadableID+"/wait", alice, map[string]any{
			"after":      afterA,
			"timeout_ms": 5000,
		}, nil)
		var wr service.WaitResult
		decodeBody(t, r, &wr)
		waitCh <- wr
	}()
	time.Sleep(40 * time.Millisecond)

	rCompC := env.do(http.MethodPost, "/api/v1/tasks/"+tC.ReadableID+"/complete", alice, map[string]any{}, map[string]string{"If-Match": `"v1"`})
	if rCompC.StatusCode != http.StatusOK {
		t.Fatalf("complete C status = %d", rCompC.StatusCode)
	}
	rCompC.Body.Close()

	select {
	case wr := <-waitCh:
		if wr.Reason != "event" || len(wr.Events) != 1 || wr.Events[0].Type != "task.unblocked" {
			t.Fatalf("expected task.unblocked event from /wait, got %+v", wr)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(wr.Events[0].Payload), &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload["unblocked_by_task_id"] != tC.ID || payload["unblocked_by_number"] != float64(tC.Number) {
			t.Fatalf("unexpected task.unblocked payload: %+v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /wait wakeup on task.unblocked")
	}

	// 2) Blocker moved to cancelled emits task.unblocked on dependent.
	tD := createTask("Task D")
	tE := createTask("Task E")
	env.do(http.MethodPost, "/api/v1/tasks/"+tD.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tE.ReadableID}, nil).Body.Close()
	rMoveE := env.do(http.MethodPost, "/api/v1/tasks/"+tE.ReadableID+"/move", alice, map[string]any{"status": "cancelled"}, map[string]string{"If-Match": `"v1"`})
	if rMoveE.StatusCode != http.StatusOK {
		t.Fatalf("move E to cancelled = %d", rMoveE.StatusCode)
	}
	rMoveE.Body.Close()

	var evD struct {
		Events []struct {
			Type string `json:"type"`
		} `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tD.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evD)
	foundUnblockedD := false
	for _, ev := range evD.Events {
		if ev.Type == "task.unblocked" {
			foundUnblockedD = true
		}
	}
	if !foundUnblockedD {
		t.Fatalf("expected task.unblocked when blocker moved to cancelled, got %+v", evD.Events)
	}

	// 3) Soft-deleting blocker emits task.unblocked on dependent.
	tF := createTask("Task F")
	tG := createTask("Task G")
	env.do(http.MethodPost, "/api/v1/tasks/"+tF.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tG.ReadableID}, nil).Body.Close()
	rDelG := env.do(http.MethodDelete, "/api/v1/tasks/"+tG.ReadableID, alice, nil, map[string]string{"If-Match": `"v1"`})
	if rDelG.StatusCode != http.StatusOK {
		t.Fatalf("delete G = %d", rDelG.StatusCode)
	}
	rDelG.Body.Close()

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tF.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evD)
	foundUnblockedF := false
	for _, ev := range evD.Events {
		if ev.Type == "task.unblocked" {
			foundUnblockedF = true
		}
	}
	if !foundUnblockedF {
		t.Fatalf("expected task.unblocked when blocker soft-deleted, got %+v", evD.Events)
	}

	// 4) Removing dependency emits task.unblocked on dependent (if dependent is non-terminal).
	tH := createTask("Task H")
	tI := createTask("Task I")
	env.do(http.MethodPost, "/api/v1/tasks/"+tH.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tI.ReadableID}, nil).Body.Close()
	rRm := env.do(http.MethodDelete, "/api/v1/tasks/"+tH.ReadableID+"/dependencies/"+tI.ReadableID, alice, nil, nil)
	if rRm.StatusCode != http.StatusNoContent {
		t.Fatalf("remove dep = %d", rRm.StatusCode)
	}
	rRm.Body.Close()

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tH.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evD)
	foundUnblockedH := false
	for _, ev := range evD.Events {
		if ev.Type == "task.unblocked" {
			foundUnblockedH = true
		}
	}
	if !foundUnblockedH {
		t.Fatalf("expected task.unblocked when dependency removed, got %+v", evD.Events)
	}

	// 5) Terminal dependent does NOT emit task.unblocked when blocker finishes.
	tDone := createTask("Done Dep")
	tBlocker := createTask("Open Blocker")
	env.do(http.MethodPost, "/api/v1/tasks/"+tDone.ReadableID+"/dependencies", alice, map[string]any{"depends_on": tBlocker.ReadableID}, nil).Body.Close()
	env.do(http.MethodPost, "/api/v1/tasks/"+tDone.ReadableID+"/complete", alice, map[string]any{}, map[string]string{"If-Match": `"v1"`}).Body.Close()
	env.do(http.MethodPost, "/api/v1/tasks/"+tBlocker.ReadableID+"/complete", alice, map[string]any{}, map[string]string{"If-Match": `"v1"`}).Body.Close()
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+tDone.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evD)
	for _, ev := range evD.Events {
		if ev.Type == "task.unblocked" {
			t.Fatalf("did not expect task.unblocked on terminal task, got %+v", evD.Events)
		}
	}
}

func TestV11IdempotencyOnCommentsLabelsDepsAndNoOpSuppression(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "IDM2", "name": "Idempotency V1.1",
	}, nil), &proj)

	var t1, t2 service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{"project_id": proj.ID, "title": "One"}, nil), &t1)
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{"project_id": proj.ID, "title": "Two"}, nil), &t2)

	// Comments idempotency: replay + mismatch 422.
	c1 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/comments", alice, map[string]any{"body": "hello"}, map[string]string{
		"Idempotency-Key": "c-key-1",
	})
	if c1.StatusCode != http.StatusCreated {
		t.Fatalf("comment 1 = %d", c1.StatusCode)
	}
	var ce1 map[string]any
	decodeBody(t, c1, &ce1)

	c2 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/comments", alice, map[string]any{"body": "hello"}, map[string]string{
		"Idempotency-Key": "c-key-1",
	})
	if c2.StatusCode != http.StatusCreated || c2.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("comment replay = (%d, replayed=%q)", c2.StatusCode, c2.Header.Get("Idempotency-Replayed"))
	}
	var ce2 map[string]any
	decodeBody(t, c2, &ce2)
	if ce2["id"] != ce1["id"] {
		t.Fatalf("comment replay created new event: %v vs %v", ce2["id"], ce1["id"])
	}

	cMismatch := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/comments", alice, map[string]any{"body": "different"}, map[string]string{
		"Idempotency-Key": "c-key-1",
	})
	if cMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("comment mismatch = %d, want 422", cMismatch.StatusCode)
	}
	cMismatch.Body.Close()

	// Labels idempotency + P1-1 no-op duplicate suppression.
	l1 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/labels", alice, map[string]any{"labels": []string{"ops"}}, map[string]string{
		"Idempotency-Key": "l-key-1",
	})
	if l1.StatusCode != http.StatusOK {
		t.Fatalf("label 1 = %d", l1.StatusCode)
	}
	l1.Body.Close()

	l2 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/labels", alice, map[string]any{"labels": []string{"ops"}}, map[string]string{
		"Idempotency-Key": "l-key-1",
	})
	if l2.StatusCode != http.StatusOK || l2.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("label replay = (%d, replayed=%q)", l2.StatusCode, l2.Header.Get("Idempotency-Replayed"))
	}
	l2.Body.Close()

	lMismatch := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/labels", alice, map[string]any{"labels": []string{"other"}}, map[string]string{
		"Idempotency-Key": "l-key-1",
	})
	if lMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("label mismatch = %d, want 422", lMismatch.StatusCode)
	}
	lMismatch.Body.Close()

	// Re-adding "ops" WITHOUT idempotency key must NOT emit a duplicate task.labels_added event.
	lDup := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/labels", alice, map[string]any{"labels": []string{"ops"}}, nil)
	if lDup.StatusCode != http.StatusOK {
		t.Fatalf("dup label = %d", lDup.StatusCode)
	}
	lDup.Body.Close()

	// Dependencies idempotency + P1-1 no-op duplicate suppression.
	d1 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/dependencies", alice, map[string]any{"depends_on": t2.ReadableID}, map[string]string{
		"Idempotency-Key": "d-key-1",
	})
	if d1.StatusCode != http.StatusCreated {
		t.Fatalf("dep 1 = %d", d1.StatusCode)
	}
	d1.Body.Close()

	d2 := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/dependencies", alice, map[string]any{"depends_on": t2.ReadableID}, map[string]string{
		"Idempotency-Key": "d-key-1",
	})
	if d2.StatusCode != http.StatusCreated || d2.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("dep replay = (%d, replayed=%q)", d2.StatusCode, d2.Header.Get("Idempotency-Replayed"))
	}
	d2.Body.Close()

	dMismatch := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/dependencies", alice, map[string]any{"depends_on": t1.ReadableID}, map[string]string{
		"Idempotency-Key": "d-key-1",
	})
	if dMismatch.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("dep mismatch = %d, want 422", dMismatch.StatusCode)
	}
	dMismatch.Body.Close()

	// Re-adding existing dependency without idempotency key must NOT emit duplicate task.dependency_added.
	dDup := env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/dependencies", alice, map[string]any{"depends_on": t2.ReadableID}, nil)
	if dDup.StatusCode != http.StatusCreated {
		t.Fatalf("dup dep = %d", dDup.StatusCode)
	}
	dDup.Body.Close()

	var evList struct {
		Events []struct {
			Type string `json:"type"`
		} `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+t1.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evList)
	counts := map[string]int{}
	for _, ev := range evList.Events {
		counts[ev.Type]++
	}
	if counts["comment.created"] != 1 || counts["task.labels_added"] != 1 || counts["task.dependency_added"] != 1 {
		t.Fatalf("unexpected event counts (expected 1 each): %+v", counts)
	}
}

func TestV11WaitZeroTimeoutPollOnceAndQueryUnknownProject404(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "POLL", "name": "Poll",
	}, nil), &proj)

	var task service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID, "title": "Poll once",
	}, nil), &task)

	// timeout_ms: 0 with after=0 immediately returns existing task.created event.
	start := time.Now()
	rHit := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/wait", alice, map[string]any{
		"after":      0,
		"timeout_ms": 0,
	}, nil)
	if rHit.StatusCode != http.StatusOK {
		t.Fatalf("wait timeout_ms=0 hit status = %d", rHit.StatusCode)
	}
	var wrHit service.WaitResult
	decodeBody(t, rHit, &wrHit)
	if wrHit.Reason != "event" || len(wrHit.Events) != 1 || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("unexpected poll-once hit: %+v (elapsed=%v)", wrHit, time.Since(start))
	}

	// timeout_ms: 0 with after=lastEventID immediately returns timeout without blocking.
	start = time.Now()
	rMiss := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/wait", alice, map[string]any{
		"after":      wrHit.Events[0].ID,
		"timeout_ms": 0,
	}, nil)
	if rMiss.StatusCode != http.StatusOK {
		t.Fatalf("wait timeout_ms=0 miss status = %d", rMiss.StatusCode)
	}
	var wrMiss service.WaitResult
	decodeBody(t, rMiss, &wrMiss)
	if wrMiss.Reason != "timeout" || len(wrMiss.Events) != 0 || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("unexpected poll-once miss: %+v (elapsed=%v)", wrMiss, time.Since(start))
	}

	// Negative timeout_ms -> 400 validation_error.
	rNeg := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/wait", alice, map[string]any{
		"after":      0,
		"timeout_ms": -5,
	}, nil)
	if rNeg.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative timeout_ms status = %d, want 400", rNeg.StatusCode)
	}
	rNeg.Body.Close()

	// Unknown project_id (key or UUID) in POST /api/v1/tasks/query -> 404 not_found.
	for _, unknown := range []string{"NOPE", "0194f3a1-1111-7000-8000-000000000000"} {
		r404 := env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
			"project_id": unknown,
		}, nil)
		if r404.StatusCode != http.StatusNotFound {
			t.Fatalf("query unknown project %q status = %d, want 404", unknown, r404.StatusCode)
		}
		var prob httpapi.Problem
		decodeBody(t, r404, &prob)
		if prob.Code != "not_found" {
			t.Fatalf("query unknown project %q code = %q, want not_found", unknown, prob.Code)
		}
	}
}

func TestV12ActorEnrichmentIncludesAndFTS5(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice", Avatar: "https://example.com/a.png"}
	coder := &actorHeaders{Login: "alice@example.com", Name: "Alice", Profile: "coder"}

	var meCoder struct {
		Actor struct {
			ID string `json:"id"`
		} `json:"actor"`
	}
	decodeBody(t, env.do(http.MethodGet, "/api/v1/me", coder, nil, nil), &meCoder)

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "ENR", "name": "Enrichment",
	}, nil), &proj)

	// Create parent task (TASK-1), blocker task (TASK-2), and child task (TASK-3) with coder as assignee.
	var parent, blocker, child service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id":  proj.ID,
		"title":       "Fix TASK-12 and foo-bar",
		"description": `Searchable a:b "unclosed AND OR NOT`,
		"labels":      []string{"backend"},
	}, nil), &parent)
	if parent.CreatedByActor == nil || parent.CreatedByActor.Handle != "alice" || parent.CreatedByActor.Kind != "human" || parent.CreatedByActor.Profile != nil || parent.CreatedByActor.Via != nil {
		t.Fatalf("unexpected human CreatedByActor: %+v", parent.CreatedByActor)
	}
	if parent.LastEventID <= 0 {
		t.Fatalf("expected positive LastEventID on create, got %d", parent.LastEventID)
	}

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Blocker",
	}, nil), &blocker)

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", coder, map[string]any{
		"project_id":     proj.ID,
		"parent_task_id": parent.ReadableID,
		"title":          "Subtask",
		"assignee_id":    meCoder.Actor.ID,
	}, nil), &child)
	if child.CreatedByActor == nil || child.CreatedByActor.Handle != "coder" || child.CreatedByActor.Kind != "agent" || child.CreatedByActor.Profile != nil || child.CreatedByActor.Via != nil {
		t.Fatalf("unexpected 1D agent CreatedByActor: %+v", child.CreatedByActor)
	}
	if child.AssigneeActor == nil || child.AssigneeActor.Handle != "coder" || child.AssigneeActor.Kind != "agent" || child.AssigneeActor.Via != nil {
		t.Fatalf("unexpected 1D agent AssigneeActor: %+v", child.AssigneeActor)
	}

	// Add dependency: parent depends on blocker; add external ref on parent.
	env.do(http.MethodPost, "/api/v1/tasks/"+parent.ReadableID+"/dependencies", alice, map[string]any{
		"depends_on": blocker.ReadableID,
	}, nil).Body.Close()
	env.do(http.MethodPost, "/api/v1/external-refs", alice, map[string]any{
		"entity_type": "task",
		"entity_id":   parent.ReadableID,
		"provider":    "github",
		"external_id": "org/repo#12",
	}, nil).Body.Close()

	// GET with all includes: labels, dependencies (includes both dependencies & dependents!), external_refs, subtasks.
	var gotParent service.TaskView
	decodeBody(t, env.do(http.MethodGet, "/api/v1/tasks/"+parent.ReadableID+"?include=labels,dependencies,external_refs,subtasks", alice, nil, nil), &gotParent)
	if len(gotParent.Labels) != 1 || len(gotParent.Dependencies) != 1 || len(gotParent.ExternalRefs) != 1 || len(gotParent.Subtasks) != 1 {
		t.Fatalf("GET includes mismatch: labels=%d deps=%d refs=%d subs=%d",
			len(gotParent.Labels), len(gotParent.Dependencies), len(gotParent.ExternalRefs), len(gotParent.Subtasks))
	}
	if !gotParent.IsBlocked || gotParent.Dependencies[0].IsBlocked {
		t.Fatalf("unexpected IsBlocked: parent=%v dep=%v", gotParent.IsBlocked, gotParent.Dependencies[0].IsBlocked)
	}
	if gotParent.Subtasks[0].ID != child.ID || gotParent.Subtasks[0].CreatedByActor == nil || gotParent.Subtasks[0].CreatedByActor.Handle != "coder" || gotParent.Subtasks[0].CreatedByActor.Kind != "agent" || gotParent.Subtasks[0].CreatedByActor.Via != nil {
		t.Fatalf("unexpected subtask enrichment: %+v", gotParent.Subtasks)
	}

	var gotBlocker service.TaskView
	decodeBody(t, env.do(http.MethodGet, "/api/v1/tasks/"+blocker.ReadableID+"?include=dependencies", alice, nil, nil), &gotBlocker)
	if len(gotBlocker.Dependents) != 1 || gotBlocker.Dependents[0].ID != parent.ID {
		t.Fatalf("expected blocker.Dependents to contain parent, got %+v", gotBlocker.Dependents)
	}
	if gotBlocker.IsBlocked || !gotBlocker.Dependents[0].IsBlocked {
		t.Fatalf("unexpected blocker/dependent IsBlocked: blocker=%v dependent=%v", gotBlocker.IsBlocked, gotBlocker.Dependents[0].IsBlocked)
	}

	// Query with includes + FTS5 edge-case strings (never 500!).
	for _, fts := range []string{"TASK-12", "foo-bar", "a:b", `"unclosed`, "AND OR NOT"} {
		var qRes service.TaskQueryResult
		r := env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
			"project_id": proj.ID,
			"query":      fts,
			"include":    []string{"labels", "dependencies", "external_refs", "subtasks"},
		}, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("FTS query %q status = %d, want 200", fts, r.StatusCode)
		}
		decodeBody(t, r, &qRes)
		if len(qRes.Tasks) != 1 || qRes.Tasks[0].ID != parent.ID {
			t.Fatalf("FTS query %q returned %+v, want [%s]", fts, qRes.Tasks, parent.ID)
		}
		if len(qRes.Tasks[0].Labels) != 1 || len(qRes.Tasks[0].Dependencies) != 1 || len(qRes.Tasks[0].ExternalRefs) != 1 || len(qRes.Tasks[0].Subtasks) != 1 {
			t.Fatalf("query includes mismatch for %q: %+v", fts, qRes.Tasks[0])
		}
	}

	// EventView includes inline actor.
	var evRes struct {
		Events []service.EventView `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+child.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evRes)
	if len(evRes.Events) == 0 || evRes.Events[0].Actor == nil || evRes.Events[0].Actor.Handle != "coder" || evRes.Events[0].Actor.Kind != "agent" || evRes.Events[0].Actor.Via != nil {
		t.Fatalf("expected EventView with 1D agent actor, got %+v", evRes.Events)
	}
}

func TestV12CompleteCRUDLifecycle(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "CRUD", "name": "CRUD",
	}, nil), &proj)

	// Labels CRUD: create, patch (rename + color), conflict 409, delete 204.
	var lbl map[string]any
	decodeBody(t, env.do(http.MethodPost, "/api/v1/labels", alice, map[string]any{"name": "bug", "color": "#ff0000"}, nil), &lbl)
	lblID := lbl["id"].(string)

	env.do(http.MethodPost, "/api/v1/labels", alice, map[string]any{"name": "feature"}, nil).Body.Close()

	rLblDup := env.do(http.MethodPatch, "/api/v1/labels/"+lblID, alice, map[string]any{"name": "feature"}, nil)
	if rLblDup.StatusCode != http.StatusConflict {
		t.Fatalf("label duplicate rename status = %d, want 409", rLblDup.StatusCode)
	}
	rLblDup.Body.Close()

	rLblPatch := env.do(http.MethodPatch, "/api/v1/labels/"+lblID, alice, map[string]any{"name": "defect", "color": "#00ff00"}, nil)
	if rLblPatch.StatusCode != http.StatusOK {
		t.Fatalf("label patch status = %d", rLblPatch.StatusCode)
	}
	decodeBody(t, rLblPatch, &lbl)
	if lbl["name"] != "defect" || lbl["color"] != "#00ff00" {
		t.Fatalf("unexpected patched label: %+v", lbl)
	}

	rLblDel := env.do(http.MethodDelete, "/api/v1/labels/"+lblID, alice, nil, nil)
	if rLblDel.StatusCode != http.StatusNoContent {
		t.Fatalf("label delete status = %d, want 204", rLblDel.StatusCode)
	}
	rLblDel.Body.Close()

	rLblDelMissing := env.do(http.MethodDelete, "/api/v1/labels/"+lblID, alice, nil, nil)
	if rLblDelMissing.StatusCode != http.StatusNotFound {
		t.Fatalf("label delete missing status = %d, want 404", rLblDelMissing.StatusCode)
	}
	rLblDelMissing.Body.Close()

	// Task soft-delete + include_deleted + restore.
	var task service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Restorable",
	}, nil), &task)

	// Restore on non-deleted task -> 409.
	rRestoreActive := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/restore", alice, map[string]any{}, map[string]string{
		"If-Match": `"v1"`,
	})
	if rRestoreActive.StatusCode != http.StatusConflict {
		t.Fatalf("restore non-deleted status = %d, want 409", rRestoreActive.StatusCode)
	}
	rRestoreActive.Body.Close()

	// Soft-delete -> v2.
	rDel := env.do(http.MethodDelete, "/api/v1/tasks/"+task.ReadableID, alice, nil, map[string]string{"If-Match": `"v1"`})
	if rDel.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d", rDel.StatusCode)
	}
	rDel.Body.Close()

	// Default query excludes deleted; include_deleted=true includes it.
	var qDef, qIncDel service.TaskQueryResult
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{"project_id": proj.ID}, nil), &qDef)
	if len(qDef.Tasks) != 0 {
		t.Fatalf("expected 0 tasks in default query after delete, got %d", len(qDef.Tasks))
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{"project_id": proj.ID, "include_deleted": true}, nil), &qIncDel)
	if len(qIncDel.Tasks) != 1 || qIncDel.Tasks[0].DeletedAt == nil {
		t.Fatalf("expected 1 deleted task with include_deleted=true, got %+v", qIncDel.Tasks)
	}

	// Restore missing If-Match -> 428; stale If-Match -> 412; valid v2 -> 200 v3.
	r428 := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/restore", alice, map[string]any{}, nil)
	if r428.StatusCode != http.StatusPreconditionRequired {
		t.Fatalf("restore without If-Match = %d, want 428", r428.StatusCode)
	}
	r428.Body.Close()

	r412 := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/restore", alice, map[string]any{}, map[string]string{"If-Match": `"v1"`})
	if r412.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("restore stale If-Match = %d, want 412", r412.StatusCode)
	}
	r412.Body.Close()

	rRestore := env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/restore", alice, map[string]any{}, map[string]string{"If-Match": `"v2"`})
	if rRestore.StatusCode != http.StatusOK || rRestore.Header.Get("ETag") != `"v3"` {
		t.Fatalf("restore status=%d etag=%q", rRestore.StatusCode, rRestore.Header.Get("ETag"))
	}
	var restored service.TaskView
	decodeBody(t, rRestore, &restored)
	if restored.DeletedAt != nil || restored.Version != 3 {
		t.Fatalf("unexpected restored task: %+v", restored)
	}

	// External refs query & delete.
	env.do(http.MethodPost, "/api/v1/external-refs", alice, map[string]any{
		"entity_type": "task", "entity_id": task.ReadableID, "provider": "linear", "external_id": "LIN-1",
	}, nil).Body.Close()

	var extList struct {
		ExternalRefs []map[string]any `json:"external_refs"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/external-refs/query", alice, map[string]any{
		"entity_type": "task", "entity_id": task.ReadableID,
	}, nil), &extList)
	if len(extList.ExternalRefs) != 1 {
		t.Fatalf("expected 1 external ref, got %+v", extList.ExternalRefs)
	}

	rExtDel := env.do(http.MethodDelete, "/api/v1/external-refs", alice, map[string]any{
		"entity_type": "task", "entity_id": task.ReadableID, "provider": "linear", "external_id": "LIN-1",
	}, nil)
	if rExtDel.StatusCode != http.StatusNoContent {
		t.Fatalf("delete external ref status = %d, want 204", rExtDel.StatusCode)
	}
	rExtDel.Body.Close()

	decodeBody(t, env.do(http.MethodPost, "/api/v1/external-refs/query", alice, map[string]any{
		"entity_type": "task", "entity_id": task.ReadableID,
	}, nil), &extList)
	if len(extList.ExternalRefs) != 0 {
		t.Fatalf("expected 0 external refs after delete, got %+v", extList.ExternalRefs)
	}

	// Add threaded comment reply on task, then delete project -> verifies FK cleanup works!
	var c1 map[string]any
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/comments", alice, map[string]any{"body": "root"}, nil), &c1)
	rootID := int64(c1["id"].(float64))
	env.do(http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/comments", alice, map[string]any{"body": "reply", "parent_event_id": rootID}, nil).Body.Close()

	rProjDel := env.do(http.MethodDelete, "/api/v1/projects/"+proj.ID, alice, nil, nil)
	if rProjDel.StatusCode != http.StatusNoContent {
		t.Fatalf("delete project status = %d, want 204", rProjDel.StatusCode)
	}
	rProjDel.Body.Close()

	rProjGet := env.do(http.MethodGet, "/api/v1/projects/"+proj.ID, alice, nil, nil)
	if rProjGet.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted project status = %d, want 404", rProjGet.StatusCode)
	}
	rProjGet.Body.Close()
}

func TestV12StartAtValidationReadyAndTimezoneQuery(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "TIME", "name": "Time",
	}, nil), &proj)

	nowMs := time.Now().UnixMilli()
	// start_at > due_at rejected on create -> 400.
	rBadCreate := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Invalid window",
		"start_at":   nowMs + 10000,
		"due_at":     nowMs + 1000,
	}, nil)
	if rBadCreate.StatusCode != http.StatusBadRequest {
		t.Fatalf("create start_at > due_at = %d, want 400", rBadCreate.StatusCode)
	}
	rBadCreate.Body.Close()

	// Create valid task and check PatchTask start_at > due_at -> 400.
	var tReady, tDeferred, tDone service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Ready",
		"start_at":   nowMs - 60_000,
		"due_at":     nowMs + 600_000,
	}, nil), &tReady)

	rBadPatch := env.do(http.MethodPatch, "/api/v1/tasks/"+tReady.ReadableID, alice, map[string]any{
		"start_at": nowMs + 999_000,
	}, map[string]string{"If-Match": `"v1"`})
	if rBadPatch.StatusCode != http.StatusBadRequest {
		t.Fatalf("patch start_at > due_at = %d, want 400", rBadPatch.StatusCode)
	}
	rBadPatch.Body.Close()

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Deferred",
		"start_at":   nowMs + 3_600_000,
	}, nil), &tDeferred)

	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id": proj.ID,
		"title":      "Done",
		"status":     "done",
	}, nil), &tDone)

	// Default query returns only tReady.
	var qRes service.TaskQueryResult
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{"project_id": proj.ID}, nil), &qRes)
	if len(qRes.Tasks) != 1 || qRes.Tasks[0].ID != tReady.ID {
		t.Fatalf("default query = %+v, want [%s]", qRes.Tasks, tReady.ID)
	}

	// ready: true excludes deferred & done; include_closed + include_deferred returns all 3.
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id":       proj.ID,
		"include_closed":   true,
		"include_deferred": true,
		"sort":             "start_at:asc",
	}, nil), &qRes)
	if len(qRes.Tasks) != 3 {
		t.Fatalf("include_closed+include_deferred = %d, want 3", len(qRes.Tasks))
	}

	// Invalid tz -> 400.
	rBadTZ := env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id": proj.ID,
		"tz":         "Not/A_Zone",
	}, nil)
	if rBadTZ.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid tz status = %d, want 400", rBadTZ.StatusCode)
	}
	rBadTZ.Body.Close()
}

func TestV12CollaborationTrioCommentsHierarchyAndBulk(t *testing.T) {
	env := newTestEnv(t)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	var proj struct {
		ID string `json:"id"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key": "G6", "name": "Collaboration Trio",
	}, nil), &proj)

	// 1. Bulk create (with idempotency + >100 limit check + partial error).
	tooMany := make([]map[string]any, 101)
	for i := range tooMany {
		tooMany[i] = map[string]any{"project_id": proj.ID, "title": fmt.Sprintf("T%d", i)}
	}
	rOver := env.do(http.MethodPost, "/api/v1/tasks/bulk/create", alice, map[string]any{"tasks": tooMany}, nil)
	if rOver.StatusCode != http.StatusBadRequest {
		t.Fatalf("bulk create >100 status = %d, want 400", rOver.StatusCode)
	}
	rOver.Body.Close()

	bulkReq := map[string]any{
		"tasks": []map[string]any{
			{"project_id": proj.ID, "title": "Root A"},
			{"project_id": proj.ID, "title": ""}, // invalid title -> per-item 400
			{"project_id": proj.ID, "title": "Blocker B"},
		},
	}
	rBulk1 := env.do(http.MethodPost, "/api/v1/tasks/bulk/create", alice, bulkReq, map[string]string{
		"Idempotency-Key": "bulk-1",
	})
	if rBulk1.StatusCode != http.StatusOK {
		t.Fatalf("bulk create status = %d", rBulk1.StatusCode)
	}
	var bulkRes service.BulkTaskResponse
	decodeBody(t, rBulk1, &bulkRes)
	if len(bulkRes.Results) != 3 || !bulkRes.Results[0].OK || bulkRes.Results[1].OK || !bulkRes.Results[2].OK {
		t.Fatalf("unexpected bulk create results: %+v", bulkRes.Results)
	}
	if bulkRes.Results[1].Status != http.StatusBadRequest || bulkRes.Results[1].Error == nil || bulkRes.Results[1].Error.Code != "validation_error" {
		t.Fatalf("unexpected bulk item 1 error: %+v", bulkRes.Results[1])
	}

	// Replay with same Idempotency-Key returns same response.
	rBulkReplay := env.do(http.MethodPost, "/api/v1/tasks/bulk/create", alice, bulkReq, map[string]string{
		"Idempotency-Key": "bulk-1",
	})
	if rBulkReplay.StatusCode != http.StatusOK || rBulkReplay.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("bulk create replay failed: status=%d replayed=%q", rBulkReplay.StatusCode, rBulkReplay.Header.Get("Idempotency-Replayed"))
	}
	rBulkReplay.Body.Close()

	rootA := bulkRes.Results[0].Task
	blockerB := bulkRes.Results[2].Task

	// 2. Hierarchy: create child under Root A, create grandchild under child, reject ancestor cycle!
	var child, grandchild service.TaskView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id":     proj.ID,
		"parent_task_id": rootA.ReadableID,
		"title":          "Child",
	}, nil), &child)
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
		"project_id":     proj.ID,
		"parent_task_id": child.ReadableID,
		"title":          "Grandchild",
	}, nil), &grandchild)

	// Setting Root A's parent to Grandchild -> 422 hierarchy_cycle!
	rCycle := env.do(http.MethodPatch, "/api/v1/tasks/"+rootA.ReadableID, alice, map[string]any{
		"parent_task_id": grandchild.ReadableID,
	}, map[string]string{"If-Match": `"v1"`})
	if rCycle.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("hierarchy cycle status = %d, want 422", rCycle.StatusCode)
	}
	var hProb httpapi.Problem
	decodeBody(t, rCycle, &hProb)
	if hProb.Code != "hierarchy_cycle" {
		t.Fatalf("hierarchy cycle code = %q, want hierarchy_cycle", hProb.Code)
	}

	// Self-parent -> 422 hierarchy_cycle.
	rSelfCycle := env.do(http.MethodPatch, "/api/v1/tasks/"+rootA.ReadableID, alice, map[string]any{
		"parent_task_id": rootA.ReadableID,
	}, map[string]string{"If-Match": `"v1"`})
	if rSelfCycle.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("self parent cycle status = %d, want 422", rSelfCycle.StatusCode)
	}
	rSelfCycle.Body.Close()

	// Query top_level_only vs parent_task_id.
	var topRes, subRes service.TaskQueryResult
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"project_id":     proj.ID,
		"top_level_only": true,
	}, nil), &topRes)
	if len(topRes.Tasks) != 2 { // rootA and blockerB
		t.Fatalf("top_level_only count = %d, want 2", len(topRes.Tasks))
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/query", alice, map[string]any{
		"parent_task_id": rootA.ReadableID,
	}, nil), &subRes)
	if len(subRes.Tasks) != 1 || subRes.Tasks[0].ID != child.ID {
		t.Fatalf("parent_task_id query = %+v, want [%s]", subRes.Tasks, child.ID)
	}

	// Clear parent_task_id with null on PATCH.
	rClearParent := env.do(http.MethodPatch, "/api/v1/tasks/"+grandchild.ReadableID, alice, map[string]any{
		"parent_task_id": nil,
	}, map[string]string{"If-Match": `"v1"`})
	if rClearParent.StatusCode != http.StatusOK {
		t.Fatalf("clear parent status = %d", rClearParent.StatusCode)
	}
	decodeBody(t, rClearParent, &grandchild)
	if grandchild.ParentTaskID != nil || grandchild.Version != 2 {
		t.Fatalf("expected cleared parent_task_id and v2, got %+v", grandchild)
	}

	// 3. Comments: threaded reply + edit + soft-delete + rejection on deleted/non-comment.
	var rootComment service.EventView
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/comments", alice, map[string]any{
		"body": "Initial comment",
	}, nil), &rootComment)

	// Reply to activity event (event 1 = task.created) -> 400.
	rBadReply := env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/comments", alice, map[string]any{
		"body":            "bad reply",
		"parent_event_id": 1,
	}, nil)
	if rBadReply.StatusCode != http.StatusBadRequest {
		t.Fatalf("reply to activity event = %d, want 400", rBadReply.StatusCode)
	}
	rBadReply.Body.Close()

	var replyComment service.EventView
	rReply := env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/comments", alice, map[string]any{
		"body":            "Threaded reply",
		"parent_event_id": rootComment.ID,
	}, nil)
	if rReply.StatusCode != http.StatusCreated {
		t.Fatalf("threaded reply status = %d", rReply.StatusCode)
	}
	decodeBody(t, rReply, &replyComment)
	if replyComment.ParentEventID == nil || *replyComment.ParentEventID != rootComment.ID {
		t.Fatalf("expected parent_event_id=%d, got %+v", rootComment.ID, replyComment)
	}

	// Edit comment -> updates payload & edited_at, emits comment.updated.
	rEdit := env.do(http.MethodPatch, fmt.Sprintf("/api/v1/tasks/%s/comments/%d", rootA.ReadableID, rootComment.ID), alice, map[string]any{
		"body": "Edited comment",
	}, nil)
	if rEdit.StatusCode != http.StatusOK {
		t.Fatalf("edit comment status = %d", rEdit.StatusCode)
	}
	var edited service.EventView
	decodeBody(t, rEdit, &edited)
	if edited.EditedAt == nil || !strings.Contains(edited.Payload, "Edited comment") {
		t.Fatalf("unexpected edited comment: %+v", edited)
	}

	// Delete comment -> 204, redacted payload, subsequent edit -> 409.
	rDelC := env.do(http.MethodDelete, fmt.Sprintf("/api/v1/tasks/%s/comments/%d", rootA.ReadableID, rootComment.ID), alice, nil, nil)
	if rDelC.StatusCode != http.StatusNoContent {
		t.Fatalf("delete comment status = %d, want 204", rDelC.StatusCode)
	}
	rDelC.Body.Close()

	rEditDel := env.do(http.MethodPatch, fmt.Sprintf("/api/v1/tasks/%s/comments/%d", rootA.ReadableID, rootComment.ID), alice, map[string]any{
		"body": "Too late",
	}, nil)
	if rEditDel.StatusCode != http.StatusConflict {
		t.Fatalf("edit deleted comment status = %d, want 409", rEditDel.StatusCode)
	}
	rEditDel.Body.Close()

	// Verify redacted comment in events/query.
	var evAfterDel struct {
		Events []service.EventView `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evAfterDel)
	var foundDeleted bool
	for _, ev := range evAfterDel.Events {
		if ev.ID == rootComment.ID {
			if ev.DeletedAt == nil || ev.Payload != `{"body":"","deleted":true}` {
				t.Fatalf("expected redacted deleted comment, got %+v", ev)
			}
			foundDeleted = true
		}
	}
	if !foundDeleted {
		t.Fatal("deleted comment missing from events/query")
	}

	// 4. Bulk patch & bulk complete (with OCC conflict + task.unblocked wakeup!).
	env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/dependencies", alice, map[string]any{
		"depends_on": blockerB.ReadableID,
	}, nil).Body.Close()

	rBulkPatch := env.do(http.MethodPost, "/api/v1/tasks/bulk/patch", alice, map[string]any{
		"items": []map[string]any{
			{"ref": rootA.ReadableID, "if_match": "v1", "title": "Root A Patched"},
			{"ref": grandchild.ReadableID, "if_match": "v1", "title": "Stale"}, // grandchild is v2!
		},
	}, nil)
	if rBulkPatch.StatusCode != http.StatusOK {
		t.Fatalf("bulk patch status = %d", rBulkPatch.StatusCode)
	}
	var patchRes service.BulkTaskResponse
	decodeBody(t, rBulkPatch, &patchRes)
	if !patchRes.Results[0].OK || patchRes.Results[0].Task.Version != 2 || patchRes.Results[1].OK || patchRes.Results[1].Status != http.StatusPreconditionFailed || patchRes.Results[1].Error.Current == nil {
		t.Fatalf("unexpected bulk patch results: %+v", patchRes.Results)
	}

	// Bulk complete blockerB -> unblocks rootA!
	rBulkComp := env.do(http.MethodPost, "/api/v1/tasks/bulk/complete", alice, map[string]any{
		"items": []map[string]any{
			{"ref": blockerB.ReadableID, "if_match": "v1"},
		},
	}, nil)
	if rBulkComp.StatusCode != http.StatusOK {
		t.Fatalf("bulk complete status = %d", rBulkComp.StatusCode)
	}
	var compRes service.BulkTaskResponse
	decodeBody(t, rBulkComp, &compRes)
	if len(compRes.Results) != 1 || !compRes.Results[0].OK || compRes.Results[0].Task.Status != "done" {
		t.Fatalf("unexpected bulk complete result: %+v", compRes.Results)
	}

	// Verify task.unblocked event on rootA.
	var evRoot struct {
		Events []service.EventView `json:"events"`
	}
	decodeBody(t, env.do(http.MethodPost, "/api/v1/tasks/"+rootA.ReadableID+"/events/query", alice, map[string]any{"after": 0}, nil), &evRoot)
	var unblocked bool
	for _, ev := range evRoot.Events {
		if ev.Type == "task.unblocked" {
			unblocked = true
		}
	}
	if !unblocked {
		t.Fatalf("expected task.unblocked on rootA after bulk complete, got %+v", evRoot.Events)
	}
}

func newTestEnvWithUI(t *testing.T, uiHandler http.Handler) *testEnv {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ui.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		t.Fatalf("store.Migrate: %v", err)
	}

	brk := broker.New()
	svc := service.New(st, brk)
	api := httpapi.NewServerWithUI(st, svc, identity.Config{
		DefaultActor: "local-default",
	}, uiHandler)
	ts := httptest.NewServer(api)

	t.Cleanup(func() {
		ts.Close()
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	return &testEnv{
		t:      t,
		store:  st,
		broker: brk,
		svc:    svc,
		server: ts,
	}
}

func TestEmbeddedUIAndCSRFSameOriginGuard(t *testing.T) {
	uiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte("<!doctype html><html><body>SPA Index</body></html>"))
	})

	env := newTestEnvWithUI(t, uiHandler)
	alice := &actorHeaders{Login: "alice@example.com", Name: "Alice"}

	// 1. GET / and SPA route /projects/CORE serve the SPA index.html.
	for _, p := range []string{"/", "/projects/CORE"} {
		resp := env.do(http.MethodGet, p, nil, nil, nil)
		body := string(decodeBody(t, resp, nil))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", p, resp.StatusCode)
		}
		if !strings.Contains(body, "SPA Index") {
			t.Fatalf("GET %s body = %q, want SPA Index", p, body)
		}
	}

	// 2. /healthz still returns JSON ok.
	healthResp := env.do(http.MethodGet, "/healthz", nil, nil, nil)
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", healthResp.StatusCode)
	}
	var healthBody map[string]string
	decodeBody(t, healthResp, &healthBody)
	if healthBody["status"] != "ok" {
		t.Fatalf("/healthz body = %+v, want status=ok", healthBody)
	}

	// 3. GET /api/v1/nonexistent never falls back to index.html (returns 404 JSON).
	defAPI := env.do(http.MethodGet, "/api/v1/nonexistent", nil, nil, nil)
	defBody := string(decodeBody(t, defAPI, nil))
	if defAPI.StatusCode != http.StatusNotFound {
		t.Fatalf("default GET /api/v1/nonexistent status = %d, want 404", defAPI.StatusCode)
	}
	if strings.Contains(defBody, "SPA Index") {
		t.Fatalf("/api/v1/nonexistent must never fall back to SPA index.html")
	}

	authAPI := env.do(http.MethodGet, "/api/v1/nonexistent", alice, nil, nil)
	authBody := string(decodeBody(t, authAPI, nil))
	if authAPI.StatusCode != http.StatusNotFound {
		t.Fatalf("auth GET /api/v1/nonexistent status = %d, want 404", authAPI.StatusCode)
	}
	if strings.Contains(authBody, "SPA Index") {
		t.Fatalf("/api/v1/nonexistent must never fall back to SPA index.html")
	}

	// Seed a project so valid POST /api/v1/tasks succeeds.
	projResp := env.do(http.MethodPost, "/api/v1/projects", alice, map[string]any{
		"key":  "CSRF",
		"name": "CSRF Test",
	}, nil)
	if projResp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d", projResp.StatusCode)
	}
	var proj map[string]any
	decodeBody(t, projResp, &proj)
	projID := proj["id"].(string)

	// 4. CSRF guard on /api/: cross-site / same-site mutating requests are rejected with 403 cross_site_request.
	for _, badSite := range []string{"cross-site", "same-site", "Cross-Site"} {
		resp := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
			"project_id": projID,
			"title":      "Blocked",
		}, map[string]string{"Sec-Fetch-Site": badSite})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("Sec-Fetch-Site=%q status = %d, want 403", badSite, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("Content-Type = %q, want application/problem+json", ct)
		}
		var prob httpapi.Problem
		decodeBody(t, resp, &prob)
		if prob.Code != "cross_site_request" {
			t.Fatalf("problem code = %q, want cross_site_request", prob.Code)
		}
	}

	// Also rejected on PATCH/PUT/DELETE.
	for _, method := range []string{http.MethodPatch, http.MethodPut, http.MethodDelete} {
		resp := env.do(method, "/api/v1/tasks/TASK-1", alice, nil, map[string]string{"Sec-Fetch-Site": "cross-site"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s Sec-Fetch-Site=cross-site status = %d, want 403", method, resp.StatusCode)
		}
		var prob httpapi.Problem
		decodeBody(t, resp, &prob)
		if prob.Code != "cross_site_request" {
			t.Fatalf("%s problem code = %q, want cross_site_request", method, prob.Code)
		}
	}

	// GET with Sec-Fetch-Site: cross-site is allowed (read-only).
	getCross := env.do(http.MethodGet, "/api/v1/me", alice, nil, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if getCross.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me with Sec-Fetch-Site=cross-site status = %d, want 200", getCross.StatusCode)
	}
	_ = getCross.Body.Close()

	// 5. Same-origin, none (case-insensitive), and omitted Sec-Fetch-Site all succeed.
	for i, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "same-origin"},
		{"Sec-Fetch-Site": "Same-Origin"},
		{"Sec-Fetch-Site": "none"},
		nil,
	} {
		resp := env.do(http.MethodPost, "/api/v1/tasks", alice, map[string]any{
			"project_id": projID,
			"title":      fmt.Sprintf("Allowed %d", i),
		}, hdr)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("allowed POST (%v) status = %d, want 201", hdr, resp.StatusCode)
		}
		_ = resp.Body.Close()
	}
}
