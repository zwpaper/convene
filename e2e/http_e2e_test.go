package e2e_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	_ "time/tzdata"

	_ "modernc.org/sqlite"
)

func TestHTTP_IdentityAndSecurityBoundary(t *testing.T) {
	srv := startServer(t)

	// 1. /healthz unauthenticated -> 200
	resp := doHTTP(t, srv.URL, http.MethodGet, "/healthz", nil, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET /healthz")
	var health map[string]string
	readJSONResp(t, resp, &health)
	if health["status"] != "ok" {
		t.Fatalf("/healthz status = %q, want ok", health["status"])
	}

	// 2. /api/v1/me without X-Actor-* headers -> 200 default local user (zero-friction local browser access)
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/me", nil, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET /api/v1/me default local user")
	var meDefault MeResponse
	readJSONResp(t, resp, &meDefault)
	if meDefault.Principal.Source != "local" || meDefault.Principal.Kind != "human" || meDefault.Actor.Handle == "" {
		t.Fatalf("unexpected default /api/v1/me: %+v", meDefault)
	}

	// 3. Switching users via X-Actor-Email + X-Actor-Name: Ada, Claude, and Bob
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada Lovelace"}
	claude := &actorCreds{Email: "claude@agent.local", Name: "Claude"}
	bob := &actorCreds{Email: "bob@example.com", Name: "Bob Builder"}

	var meAdaRaw, meClaudeRaw, meBobRaw map[string]any
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/me", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "me ada")
	readJSONResp(t, resp, &meAdaRaw)
	if _, hasCan := meAdaRaw["can"]; hasCan {
		t.Fatalf("/api/v1/me must not include 'can' field: %+v", meAdaRaw)
	}

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/me", claude, nil, nil)
	assertStatus(t, resp, http.StatusOK, "me claude")
	readJSONResp(t, resp, &meClaudeRaw)

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/me", bob, nil, nil)
	assertStatus(t, resp, http.StatusOK, "me bob")
	readJSONResp(t, resp, &meBobRaw)

	adaPrincipal := meAdaRaw["principal"].(map[string]any)
	adaActor := meAdaRaw["actor"].(map[string]any)
	claudePrincipal := meClaudeRaw["principal"].(map[string]any)
	claudeActor := meClaudeRaw["actor"].(map[string]any)
	bobPrincipal := meBobRaw["principal"].(map[string]any)
	bobActor := meBobRaw["actor"].(map[string]any)

	if adaPrincipal["id"] == claudePrincipal["id"] {
		t.Fatalf("ada and claude must have distinct principal.id in 1D identity: %v", adaPrincipal["id"])
	}
	if adaActor["id"] == claudeActor["id"] {
		t.Fatalf("ada and claude must have distinct actor.id")
	}
	if claudePrincipal["kind"] != "human" {
		t.Fatalf("claude principal.kind = %v, want human", claudePrincipal["kind"])
	}
	if claudeActor["handle"] != "claude" || claudeActor["display_name"] != "Claude" || claudeActor["profile"] != nil {
		t.Fatalf("unexpected claude actor: %+v", claudeActor)
	}
	if bobPrincipal["id"] == adaPrincipal["id"] {
		t.Fatalf("bob and ada must have distinct principals")
	}

	// GET /api/v1/actors lists all 4 actors (default + ada + claude + bob)
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/actors", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET /api/v1/actors")
	var actorsRes struct {
		Actors []Actor `json:"actors"`
	}
	readJSONResp(t, resp, &actorsRes)
	if len(actorsRes.Actors) != 4 {
		t.Fatalf("len(actors) = %d, want 4", len(actorsRes.Actors))
	}

	// 4. CSRF cross-site guard returns 403 cross_site_request on mutating /api/ requests.
	var prob Problem
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key":  "CSRF",
		"name": "CSRF",
	}, map[string]string{"Sec-Fetch-Site": "cross-site"})
	assertStatus(t, resp, http.StatusForbidden, "CSRF cross-site POST")
	readJSONResp(t, resp, &prob)
	if prob.Code != "cross_site_request" {
		t.Fatalf("CSRF problem code = %q, want cross_site_request", prob.Code)
	}

	// 5. Embedded Web UI GET / serves HTML when built assets exist.
	resp = doHTTP(t, srv.URL, http.MethodGet, "/", nil, nil, nil)
	if resp.StatusCode == http.StatusOK {
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET / Content-Type = %q, want text/html", ct)
		}
	}
	_ = resp.Body.Close()

	// 7. Verify body spoofing of created_by / updated_by / actor_id is ignored.
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key":  "SEC",
		"name": "Security",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create SEC project")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", bob, map[string]any{
		"project_id": "SEC",
		"title":      "Anti-spoof task",
		"created_by": adaActor["id"],
		"updated_by": adaActor["id"],
		"actor_id":   adaActor["id"],
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create task with spoofed actor fields")
	var createdTask Task
	readJSONResp(t, resp, &createdTask)
	if createdTask.CreatedBy != bobActor["id"] || createdTask.UpdatedBy != bobActor["id"] {
		t.Fatalf("spoofed created_by/updated_by leaked: created_by=%s updated_by=%s want=%v",
			createdTask.CreatedBy, createdTask.UpdatedBy, bobActor["id"])
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+createdTask.ReadableID+"/events/query", bob, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query events for spoof check")
	var evRes struct {
		Events []Event `json:"events"`
	}
	readJSONResp(t, resp, &evRes)
	if len(evRes.Events) == 0 || evRes.Events[0].ActorID != bobActor["id"] {
		t.Fatalf("spoofed event actor_id leaked: %+v", evRes.Events)
	}
}

func TestHTTP_ProjectFullLifecycle(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	// Create project CORE
	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key":         "CORE",
		"name":        "Core Platform",
		"description": "Initial core desc",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create CORE")
	var proj Project
	readJSONResp(t, resp, &proj)
	if proj.Key != "CORE" || proj.Name != "Core Platform" || proj.ArchivedAt != nil {
		t.Fatalf("unexpected created project: %+v", proj)
	}

	// List/query projects
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query projects")
	var listRes struct {
		Projects []Project `json:"projects"`
	}
	readJSONResp(t, resp, &listRes)
	if len(listRes.Projects) != 1 || listRes.Projects[0].ID != proj.ID {
		t.Fatalf("unexpected project query: %+v", listRes.Projects)
	}

	// Get by UUID and by key
	for _, ref := range []string{proj.ID, "CORE"} {
		resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/projects/"+ref, ada, nil, nil)
		assertStatus(t, resp, http.StatusOK, "get project by "+ref)
		var got Project
		readJSONResp(t, resp, &got)
		if got.ID != proj.ID {
			t.Fatalf("get project(%s) id=%s, want %s", ref, got.ID, proj.ID)
		}
	}

	// Update name & description
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/projects/CORE", ada, map[string]any{
		"name":        "Core V2",
		"description": "Updated desc",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "patch project name/desc")
	readJSONResp(t, resp, &proj)
	if proj.Name != "Core V2" || proj.Description != "Updated desc" {
		t.Fatalf("updated project mismatch: %+v", proj)
	}

	// Archive
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/projects/"+proj.ID, ada, map[string]any{
		"archived": true,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "archive project")
	readJSONResp(t, resp, &proj)
	if proj.ArchivedAt == nil {
		t.Fatalf("expected archived_at non-nil")
	}

	// Default query excludes archived; include_archived: true includes it
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query excluding archived")
	readJSONResp(t, resp, &listRes)
	if len(listRes.Projects) != 0 {
		t.Fatalf("expected 0 active projects, got %d", len(listRes.Projects))
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects/query", ada, map[string]any{
		"include_archived": true,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "query including archived")
	readJSONResp(t, resp, &listRes)
	if len(listRes.Projects) != 1 || listRes.Projects[0].ID != proj.ID {
		t.Fatalf("expected archived project included, got %+v", listRes.Projects)
	}

	// Unarchive
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/projects/CORE", ada, map[string]any{
		"archived": false,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "unarchive project")
	readJSONResp(t, resp, &proj)
	if proj.ArchivedAt != nil {
		t.Fatalf("expected archived_at nil after unarchive, got %v", *proj.ArchivedAt)
	}

	// Seed task + threaded comments + external_refs on project AND task before delete
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "CORE",
		"title":      "Task inside CORE",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create task in CORE")
	var task Task
	readJSONResp(t, resp, &task)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/comments", ada, map[string]any{
		"body": "Root comment",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "root comment")
	var rootEv Event
	readJSONResp(t, resp, &rootEv)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/comments", ada, map[string]any{
		"body":            "Threaded reply",
		"parent_event_id": rootEv.ID,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "threaded reply")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs", ada, map[string]any{
		"entity_type": "project",
		"entity_id":   "CORE",
		"provider":    "github",
		"external_id": "org/core",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "project external ref")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs", ada, map[string]any{
		"entity_type": "task",
		"entity_id":   task.ReadableID,
		"provider":    "github",
		"external_id": "org/core#1",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "task external ref")
	_ = resp.Body.Close()

	// Delete project (must cascade cleanly with no FK errors)
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/projects/CORE", ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "delete project CORE")
	_ = resp.Body.Close()

	// Verify project, task, and polymorphic external_refs are gone
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/projects/CORE", ada, nil, nil)
	assertStatus(t, resp, http.StatusNotFound, "get deleted project")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+task.ID, ada, nil, nil)
	assertStatus(t, resp, http.StatusNotFound, "get task of deleted project")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs/lookup", ada, map[string]any{
		"provider":    "github",
		"external_id": "org/core",
		"entity_type": "project",
	}, nil)
	assertStatus(t, resp, http.StatusNotFound, "lookup deleted project external_ref")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs/lookup", ada, map[string]any{
		"provider":    "github",
		"external_id": "org/core#1",
		"entity_type": "task",
	}, nil)
	assertStatus(t, resp, http.StatusNotFound, "lookup deleted task external_ref")
	_ = resp.Body.Close()
}

func TestHTTP_LabelFullLifecycle(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "LBL", "name": "Labels",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create LBL")
	_ = resp.Body.Close()

	// Create labels bug & urgent
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/labels", ada, map[string]any{
		"name": "bug", "color": "#ff0000",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create label bug")
	var bugLbl Label
	readJSONResp(t, resp, &bugLbl)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/labels", ada, map[string]any{
		"name": "urgent", "color": "#ff9900",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create label urgent")
	var urgentLbl Label
	readJSONResp(t, resp, &urgentLbl)

	// List/query labels
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/labels/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query labels")
	var lblList struct {
		Labels []Label `json:"labels"`
	}
	readJSONResp(t, resp, &lblList)
	if len(lblList.Labels) != 2 {
		t.Fatalf("len(labels) = %d, want 2", len(lblList.Labels))
	}

	// Update label PATCH /api/v1/labels/{id}
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/labels/"+bugLbl.ID, ada, map[string]any{
		"name":  "defect",
		"color": "#cc0000",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "patch label")
	readJSONResp(t, resp, &bugLbl)
	if bugLbl.Name != "defect" || bugLbl.Color == nil || *bugLbl.Color != "#cc0000" {
		t.Fatalf("updated label mismatch: %+v", bugLbl)
	}

	// Create task to attach labels
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "LBL", "title": "Labelled task",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create task")
	var task Task
	readJSONResp(t, resp, &task)

	// Attach with Idempotency-Key
	attachBody := map[string]any{"labels": []string{"defect", "urgent"}}
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/labels", ada, attachBody, map[string]string{
		"Idempotency-Key": "lbl-attach-1",
	})
	assertStatus(t, resp, http.StatusOK, "attach labels")
	var attachOut struct {
		Labels []Label `json:"labels"`
	}
	readJSONResp(t, resp, &attachOut)
	if len(attachOut.Labels) != 2 {
		t.Fatalf("attached labels len = %d, want 2", len(attachOut.Labels))
	}

	// Replay with same Idempotency-Key
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/labels", ada, attachBody, map[string]string{
		"Idempotency-Key": "lbl-attach-1",
	})
	assertStatus(t, resp, http.StatusOK, "replay attach labels")
	if resp.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true, got %q", resp.Header.Get("Idempotency-Replayed"))
	}
	_ = resp.Body.Close()

	// Mismatch with same Idempotency-Key -> 422
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/labels", ada, map[string]any{
		"labels": []string{"other"},
	}, map[string]string{
		"Idempotency-Key": "lbl-attach-1",
	})
	assertStatus(t, resp, http.StatusUnprocessableEntity, "idempotency mismatch on labels")
	_ = resp.Body.Close()

	// Idempotent re-attach without Idempotency-Key emits NO duplicate task.labels_added event
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/labels", ada, attachBody, nil)
	assertStatus(t, resp, http.StatusOK, "re-attach same labels")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/events/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "events after re-attach")
	var evOut struct {
		Events []Event `json:"events"`
	}
	readJSONResp(t, resp, &evOut)
	labelAddedCount := 0
	for _, ev := range evOut.Events {
		if ev.Type == "task.labels_added" {
			labelAddedCount++
		}
	}
	if labelAddedCount != 1 {
		t.Fatalf("task.labels_added event count = %d, want 1", labelAddedCount)
	}

	// Detach label by name
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/tasks/"+task.ReadableID+"/labels/defect", ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "detach label defect")
	_ = resp.Body.Close()

	// Detaching an unattached label emits NO task.label_removed event
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/tasks/"+task.ReadableID+"/labels/defect", ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "detach unattached label defect")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/events/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "events after unattached detach")
	readJSONResp(t, resp, &evOut)
	labelRemovedCount := 0
	for _, ev := range evOut.Events {
		if ev.Type == "task.label_removed" {
			labelRemovedCount++
		}
	}
	if labelRemovedCount != 1 {
		t.Fatalf("task.label_removed count after unattached detach = %d, want 1", labelRemovedCount)
	}

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+task.ReadableID+"?include=labels", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "get task after detach")
	readJSONResp(t, resp, &task)
	if len(task.Labels) != 1 || task.Labels[0].Name != "urgent" {
		t.Fatalf("expected only urgent label remaining, got %+v", task.Labels)
	}

	// Detach label by UUID works and emits task.label_removed
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/tasks/"+task.ReadableID+"/labels/"+urgentLbl.ID, ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "detach label urgent by UUID")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+task.ReadableID+"?include=labels", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "get task after UUID detach")
	readJSONResp(t, resp, &task)
	if len(task.Labels) != 0 {
		t.Fatalf("expected 0 labels after UUID detach, got %+v", task.Labels)
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/events/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "events after UUID detach")
	readJSONResp(t, resp, &evOut)
	labelRemovedCount = 0
	for _, ev := range evOut.Events {
		if ev.Type == "task.label_removed" {
			labelRemovedCount++
		}
	}
	if labelRemovedCount != 2 {
		t.Fatalf("task.label_removed count after UUID detach = %d, want 2", labelRemovedCount)
	}

	// Re-attach urgent before testing DeleteLabel cascade
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+task.ReadableID+"/labels", ada, map[string]any{"labels": []string{"urgent"}}, nil)
	assertStatus(t, resp, http.StatusOK, "re-attach urgent")
	_ = resp.Body.Close()

	// Delete label
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/labels/"+urgentLbl.ID, ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "delete label urgent")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+task.ReadableID+"?include=labels", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "get task after label deletion")
	readJSONResp(t, resp, &task)
	if len(task.Labels) != 0 {
		t.Fatalf("expected 0 labels after label delete, got %+v", task.Labels)
	}
}

func TestHTTP_TaskFullLifecycleOCCAndRebalance(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}
	adaClaude := &actorCreds{Email: "claude@agent.local", Name: "Claude"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "CORE", "name": "Core",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create CORE")
	_ = resp.Body.Close()

	// Get ada's actor ID for assign check
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/me", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "me ada")
	var meAda MeResponse
	readJSONResp(t, resp, &meAda)

	// Create task with Idempotency-Key by 1D agent claude
	createPayload := map[string]any{
		"project_id":  "CORE",
		"title":       "First task",
		"description": "hello",
		"status":      "backlog",
		"priority":    2,
	}
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", adaClaude, createPayload, map[string]string{
		"Idempotency-Key": "create-t1",
	})
	assertStatus(t, resp, http.StatusCreated, "create TASK-1")
	if etag := resp.Header.Get("ETag"); etag != `"v1"` {
		t.Fatalf("ETag = %q, want \"v1\"", etag)
	}
	var t1 Task
	readJSONResp(t, resp, &t1)
	if t1.ReadableID != "TASK-1" || t1.LastEventID <= 0 {
		t.Fatalf("unexpected TASK-1: %+v", t1)
	}
	if t1.CreatedByActor == nil || t1.CreatedByActor.Handle != "claude" || t1.CreatedByActor.Kind != "human" || t1.CreatedByActor.Profile != nil || t1.CreatedByActor.Via != nil {
		t.Fatalf("expected 1D claude created_by_actor with profile=nil, via=nil, got %+v", t1.CreatedByActor)
	}

	// Idempotency replay
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", adaClaude, createPayload, map[string]string{
		"Idempotency-Key": "create-t1",
	})
	assertStatus(t, resp, http.StatusCreated, "replay create TASK-1")
	if resp.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true")
	}
	var t1Replay Task
	readJSONResp(t, resp, &t1Replay)
	if t1Replay.ID != t1.ID {
		t.Fatalf("replayed task ID mismatch: %s vs %s", t1Replay.ID, t1.ID)
	}

	// Idempotency mismatch -> 422
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", adaClaude, map[string]any{
		"project_id": "CORE",
		"title":      "Different title",
	}, map[string]string{
		"Idempotency-Key": "create-t1",
	})
	assertStatus(t, resp, http.StatusUnprocessableEntity, "idempotency mismatch on task create")
	_ = resp.Body.Close()

	// Dual ID resolution: UUIDv7, TASK-1, #1
	for _, ref := range []string{t1.ID, "TASK-1", "#1"} {
		resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+strings.ReplaceAll(ref, "#", "%23"), ada, nil, nil)
		assertStatus(t, resp, http.StatusOK, "get by ref "+ref)
		var got Task
		readJSONResp(t, resp, &got)
		if got.ID != t1.ID {
			t.Fatalf("ref %s resolved to %s, want %s", ref, got.ID, t1.ID)
		}
	}

	// Empty include preservation vs omitted include keys on a bare task
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/TASK-1", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET bare task without include")
	var rawBare map[string]any
	readJSONResp(t, resp, &rawBare)
	for _, k := range []string{"labels", "dependencies", "dependents", "external_refs", "subtasks"} {
		if _, exists := rawBare[k]; exists {
			t.Fatalf("expected key %q omitted when include is absent, got %v", k, rawBare[k])
		}
	}

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/TASK-1?include=labels,dependencies,external_refs,subtasks", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET bare task with all includes")
	var rawIncluded map[string]any
	readJSONResp(t, resp, &rawIncluded)
	for _, k := range []string{"labels", "dependencies", "dependents", "external_refs", "subtasks"} {
		val, exists := rawIncluded[k]
		if !exists {
			t.Fatalf("expected key %q present as [] when explicitly requested in include", k)
		}
		arr, ok := val.([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("expected key %q to be empty JSON array [], got %#v", k, val)
		}
	}

	// If-None-Match -> 304
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/TASK-1", ada, nil, map[string]string{
		"If-None-Match": `"v1"`,
	})
	assertStatus(t, resp, http.StatusNotModified, "GET with matching If-None-Match")
	_ = resp.Body.Close()

	// Mandatory OCC: PATCH without If-Match -> 428
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/TASK-1", ada, map[string]any{
		"status": "todo",
	}, nil)
	assertStatus(t, resp, http.StatusPreconditionRequired, "PATCH without If-Match")
	_ = resp.Body.Close()

	// Valid PATCH: backlog -> todo (v1 -> v2)
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/TASK-1", ada, map[string]any{
		"status": "todo",
	}, map[string]string{"If-Match": `"v1"`})
	assertStatus(t, resp, http.StatusOK, "PATCH backlog -> todo")
	if resp.Header.Get("ETag") != `"v2"` {
		t.Fatalf("ETag = %q, want \"v2\"", resp.Header.Get("ETag"))
	}
	readJSONResp(t, resp, &t1)

	// Stale If-Match -> 412 with current snapshot
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/TASK-1", ada, map[string]any{
		"status": "in_progress",
	}, map[string]string{"If-Match": `"v1"`})
	assertStatus(t, resp, http.StatusPreconditionFailed, "PATCH stale If-Match")
	var prob412 Problem
	readJSONResp(t, resp, &prob412)
	if prob412.Code != "version_conflict" || prob412.Current == nil || prob412.Current.Version != 2 {
		t.Fatalf("unexpected 412 problem: %+v", prob412)
	}

	// Self-heal retry using current.version -> in_progress (v2 -> v3)
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/TASK-1", ada, map[string]any{
		"status": "in_progress",
	}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, prob412.Current.Version)})
	assertStatus(t, resp, http.StatusOK, "self-heal PATCH -> in_progress")
	readJSONResp(t, resp, &t1)
	if t1.Status != "in_progress" || t1.Version != 3 {
		t.Fatalf("unexpected task after self-heal: %+v", t1)
	}

	// complete -> done (v3 -> v4)
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/complete", ada, map[string]any{},
		map[string]string{"If-Match": `"v3"`})
	assertStatus(t, resp, http.StatusOK, "complete TASK-1")
	readJSONResp(t, resp, &t1)
	if t1.Status != "done" || t1.CompletedAt == nil || t1.Version != 4 {
		t.Fatalf("unexpected completed task: %+v", t1)
	}

	// reopen -> todo (v4 -> v5)
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/reopen", ada, map[string]any{},
		map[string]string{"If-Match": `"v4"`})
	assertStatus(t, resp, http.StatusOK, "reopen TASK-1")
	readJSONResp(t, resp, &t1)
	if t1.Status != "todo" || t1.CompletedAt != nil || t1.Version != 5 {
		t.Fatalf("unexpected reopened task: %+v", t1)
	}

	// assign -> unassign (v5 -> v6 -> v7)
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/assign", ada, map[string]any{
		"assignee_id": meAda.Actor.ID,
	}, map[string]string{"If-Match": `"v5"`})
	assertStatus(t, resp, http.StatusOK, "assign TASK-1")
	readJSONResp(t, resp, &t1)
	if t1.AssigneeID == nil || *t1.AssigneeID != meAda.Actor.ID {
		t.Fatalf("expected assignee=%s, got %v", meAda.Actor.ID, t1.AssigneeID)
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/unassign", ada, map[string]any{},
		map[string]string{"If-Match": `"v6"`})
	assertStatus(t, resp, http.StatusOK, "unassign TASK-1")
	readJSONResp(t, resp, &t1)
	if t1.AssigneeID != nil || t1.Version != 7 {
		t.Fatalf("expected unassigned v7, got %+v", t1)
	}

	// move status + fractional position + rebalance
	// Create 2 more todo tasks at pos 1.0 and 2.0 (while TASK-1 is at pos 1.0, move TASK-1 to explicit pos 3.0 first or use new tasks)
	// Actually let's move TASK-1 to backlog, then create T2(pos=1.0), T3(pos=2.0) in todo, and move TASK-1 + more tasks between them to trigger rebalance!
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/move", ada, map[string]any{
		"status":   "backlog",
		"position": 1.0,
	}, map[string]string{"If-Match": `"v7"`})
	assertStatus(t, resp, http.StatusOK, "move TASK-1 to backlog")
	readJSONResp(t, resp, &t1)

	var anchorA, anchorB Task
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "CORE", "title": "Anchor A", "status": "todo", "position": 1.0,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create Anchor A")
	readJSONResp(t, resp, &anchorA)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "CORE", "title": "Anchor B", "status": "todo", "position": 2.0,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create Anchor B")
	readJSONResp(t, resp, &anchorB)

	// Repeatedly insert between anchorA and the current immediate neighbor until spacing < 0.01 triggers rebalance.
	rightRef := anchorB.ReadableID
	for i := 0; i < 8; i++ {
		var mover Task
		resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
			"project_id": "CORE", "title": fmt.Sprintf("Mover-%d", i), "status": "todo",
		}, nil)
		assertStatus(t, resp, http.StatusCreated, "create mover")
		readJSONResp(t, resp, &mover)

		resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+mover.ReadableID+"/move", ada, map[string]any{
			"status": "todo",
			"after":  anchorA.ReadableID,
			"before": rightRef,
		}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, mover.Version)})
		assertStatus(t, resp, http.StatusOK, "fractional move")
		var moved Task
		readJSONResp(t, resp, &moved)
		rightRef = moved.ReadableID
	}

	// Verify all todo tasks sorted by position:asc have strictly increasing integer positions after rebalance
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"project_id": "CORE",
		"statuses":   []string{"todo"},
		"sort":       "position:asc",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "query rebalanced todo tasks")
	var todoRes TaskQueryResult
	readJSONResp(t, resp, &todoRes)
	if len(todoRes.Tasks) != 10 {
		t.Fatalf("len(todo) = %d, want 10", len(todoRes.Tasks))
	}
	for i, tk := range todoRes.Tasks {
		wantPos := float64(i + 1)
		if tk.Position != wantPos {
			t.Fatalf("after rebalance task[%d] (%s) position = %v, want %v", i, tk.ReadableID, tk.Position, wantPos)
		}
	}

	// soft-delete TASK-1 -> default query excludes -> include_deleted includes -> restore -> active again
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/tasks/TASK-1", ada, nil,
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "delete TASK-1")
	readJSONResp(t, resp, &t1)
	if t1.DeletedAt == nil {
		t.Fatalf("expected deleted_at set on TASK-1")
	}

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/TASK-1", ada, nil, nil)
	assertStatus(t, resp, http.StatusNotFound, "GET soft-deleted TASK-1")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"project_id":      "CORE",
		"include_deleted": true,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "query include_deleted")
	var delQ TaskQueryResult
	readJSONResp(t, resp, &delQ)
	foundDeleted := false
	for _, tk := range delQ.Tasks {
		if tk.ID == t1.ID && tk.DeletedAt != nil {
			foundDeleted = true
		}
	}
	if !foundDeleted {
		t.Fatalf("TASK-1 not found in include_deleted query")
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/restore", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "restore TASK-1")
	var restored Task
	readJSONResp(t, resp, &restored)
	if restored.DeletedAt != nil {
		t.Fatalf("expected deleted_at nil after restore, got %v", *restored.DeletedAt)
	}
	t1 = restored

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/TASK-1", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "GET restored TASK-1")
	_ = resp.Body.Close()

	// No-op PATCH {} and double complete / reopen keep version unchanged and emit no spurious events
	countEvents := func(ref string) int {
		r := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+ref+"/events/query", ada, map[string]any{"limit": 200}, nil)
		assertStatus(t, r, http.StatusOK, "query events for "+ref)
		var out struct {
			Events []Event `json:"events"`
		}
		readJSONResp(t, r, &out)
		return len(out.Events)
	}
	evBefore := countEvents("TASK-1")

	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/TASK-1", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "no-op PATCH {}")
	var noopPatched Task
	readJSONResp(t, resp, &noopPatched)
	if noopPatched.Version != t1.Version {
		t.Fatalf("no-op PATCH {} bumped version from %d to %d", t1.Version, noopPatched.Version)
	}
	if evAfter := countEvents("TASK-1"); evAfter != evBefore {
		t.Fatalf("no-op PATCH {} emitted spurious event: before=%d after=%d", evBefore, evAfter)
	}

	// Complete once -> bumps version +1
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/complete", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "complete restored TASK-1")
	readJSONResp(t, resp, &t1)
	evBefore = countEvents("TASK-1")

	// Double complete -> version unchanged, no spurious event
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/complete", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "double complete TASK-1")
	var doubleCompleted Task
	readJSONResp(t, resp, &doubleCompleted)
	if doubleCompleted.Version != t1.Version {
		t.Fatalf("double complete bumped version from %d to %d", t1.Version, doubleCompleted.Version)
	}
	if evAfter := countEvents("TASK-1"); evAfter != evBefore {
		t.Fatalf("double complete emitted spurious event: before=%d after=%d", evBefore, evAfter)
	}

	// Reopen once -> bumps version +1, double reopen -> no-op
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/reopen", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "reopen TASK-1")
	readJSONResp(t, resp, &t1)
	evBefore = countEvents("TASK-1")

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/TASK-1/reopen", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, t1.Version)})
	assertStatus(t, resp, http.StatusOK, "double reopen TASK-1")
	var doubleReopened Task
	readJSONResp(t, resp, &doubleReopened)
	if doubleReopened.Version != t1.Version {
		t.Fatalf("double reopen bumped version from %d to %d", t1.Version, doubleReopened.Version)
	}
	if evAfter := countEvents("TASK-1"); evAfter != evBefore {
		t.Fatalf("double reopen emitted spurious event: before=%d after=%d", evBefore, evAfter)
	}
}

func TestHTTP_DependenciesDerivedBlockedAndWait(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "DEP", "name": "Deps",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create DEP")
	_ = resp.Body.Close()

	var taskA, taskB Task
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "DEP", "title": "Blocker A",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create A")
	readJSONResp(t, resp, &taskA)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "DEP", "title": "Dependent B",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create B")
	readJSONResp(t, resp, &taskB)

	// B depends on A with Idempotency-Key
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskB.ReadableID+"/dependencies", ada, map[string]any{
		"depends_on": taskA.ReadableID,
	}, map[string]string{"Idempotency-Key": "dep-b-a"})
	assertStatus(t, resp, http.StatusCreated, "add B depends_on A")
	_ = resp.Body.Close()

	// Idempotency replay
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskB.ReadableID+"/dependencies", ada, map[string]any{
		"depends_on": taskA.ReadableID,
	}, map[string]string{"Idempotency-Key": "dep-b-a"})
	assertStatus(t, resp, http.StatusCreated, "replay add dep")
	if resp.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true on dep")
	}
	_ = resp.Body.Close()

	// Cycle A depends_on B -> 422
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskA.ReadableID+"/dependencies", ada, map[string]any{
		"depends_on": taskB.ReadableID,
	}, nil)
	assertStatus(t, resp, http.StatusUnprocessableEntity, "cycle A -> B")
	var prob Problem
	readJSONResp(t, resp, &prob)
	if prob.Code != "dependency_cycle" {
		t.Fatalf("cycle problem code = %q, want dependency_cycle", prob.Code)
	}

	// Self dependency -> 422
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskA.ReadableID+"/dependencies", ada, map[string]any{
		"depends_on": taskA.ReadableID,
	}, nil)
	assertStatus(t, resp, http.StatusUnprocessableEntity, "self dependency")
	_ = resp.Body.Close()

	// Query blocked: true / blocked: false / ready: true
	checkSingleResult := func(body map[string]any, wantID, label string) {
		resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, body, nil)
		assertStatus(t, resp, http.StatusOK, label)
		var qres TaskQueryResult
		readJSONResp(t, resp, &qres)
		if len(qres.Tasks) != 1 || qres.Tasks[0].ID != wantID {
			t.Fatalf("%s: got %+v, want single task %s", label, qres.Tasks, wantID)
		}
	}
	checkSingleResult(map[string]any{"blocked": true}, taskB.ID, "blocked=true")
	checkSingleResult(map[string]any{"blocked": false}, taskA.ID, "blocked=false")
	checkSingleResult(map[string]any{"ready": true}, taskA.ID, "ready=true")

	// GET /tasks/B?include=dependencies and GET /tasks/A?include=dependencies
	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+taskB.ReadableID+"?include=dependencies", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "get B include=dependencies")
	readJSONResp(t, resp, &taskB)
	if len(taskB.Dependencies) != 1 || taskB.Dependencies[0].ID != taskA.ID {
		t.Fatalf("expected B.Dependencies=[A], got %+v", taskB.Dependencies)
	}
	if !taskB.IsBlocked {
		t.Fatalf("expected B.IsBlocked=true")
	}

	resp = doHTTP(t, srv.URL, http.MethodGet, "/api/v1/tasks/"+taskA.ReadableID+"?include=dependencies", ada, nil, nil)
	assertStatus(t, resp, http.StatusOK, "get A include=dependencies")
	var gotA Task
	readJSONResp(t, resp, &gotA)
	if len(gotA.Dependents) != 1 || gotA.Dependents[0].ID != taskB.ID {
		t.Fatalf("expected A.Dependents=[B], got %+v", gotA.Dependents)
	}

	// timeout_ms: 0 poll-once returns immediately without blocking
	start := time.Now()
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskB.ReadableID+"/wait", ada, map[string]any{
		"after":      taskB.LastEventID,
		"timeout_ms": 0,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "wait timeout_ms=0")
	var pollRes WaitResult
	readJSONResp(t, resp, &pollRes)
	if pollRes.Reason != "timeout" || len(pollRes.Events) != 0 {
		t.Fatalf("unexpected poll-once result: %+v", pollRes)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout_ms=0 took too long: %v", elapsed)
	}

	// Concurrent /wait on B from last_event_id; complete A -> B wakes with task.unblocked
	waitDone := make(chan WaitResult, 1)
	waitErr := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		body, _ := json.Marshal(map[string]any{
			"after":      taskB.LastEventID,
			"timeout_ms": 10000,
		})
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/v1/tasks/"+taskB.ReadableID+"/wait", strings.NewReader(string(body)))
		if err != nil {
			waitErr <- err
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Actor-Email", ada.Email)
		req.Header.Set("X-Actor-Name", ada.Name)
		resp, err := (&http.Client{Timeout: 25 * time.Second}).Do(req)
		if err != nil {
			waitErr <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			waitErr <- fmt.Errorf("wait HTTP %d", resp.StatusCode)
			return
		}
		var res WaitResult
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			waitErr <- err
			return
		}
		waitDone <- res
	}()

	time.Sleep(100 * time.Millisecond)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+taskA.ReadableID+"/complete", ada, map[string]any{},
		map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, taskA.Version)})
	assertStatus(t, resp, http.StatusOK, "complete A to unblock B")
	_ = resp.Body.Close()

	select {
	case err := <-waitErr:
		t.Fatalf("concurrent wait failed: %v", err)
	case res := <-waitDone:
		if res.Reason != "event" || len(res.Events) == 0 {
			t.Fatalf("expected event wakeup, got %+v", res)
		}
		foundUnblocked := false
		for _, ev := range res.Events {
			if ev.Type == "task.unblocked" {
				foundUnblocked = true
			}
		}
		if !foundUnblocked {
			t.Fatalf("expected task.unblocked event, got %+v", res.Events)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for task.unblocked wakeup")
	}
	wg.Wait()
}

func TestHTTP_QueryDeferTZFTS5AndPagination(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "QRY", "name": "Query",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create QRY")
	_ = resp.Body.Close()

	now := time.Now().UTC()
	futureStart := now.Add(24 * time.Hour).UnixMilli()
	pastDue := now.Add(-2 * time.Hour).UnixMilli()

	// start_at > due_at rejected with 400
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "QRY",
		"title":      "Invalid window",
		"start_at":   futureStart,
		"due_at":     pastDue,
	}, nil)
	assertStatus(t, resp, http.StatusBadRequest, "start_at > due_at")
	_ = resp.Body.Close()

	// Create: active task, closed task, deferred task
	var activeT, closedT, deferredT Task
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id":  "QRY",
		"title":       "Active foo-bar a:b",
		"description": "Contains TASK-1 and punctuation",
		"labels":      []string{"search"},
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create activeT")
	readJSONResp(t, resp, &activeT)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "QRY",
		"title":      "Closed task",
		"status":     "done",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create closedT")
	readJSONResp(t, resp, &closedT)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "QRY",
		"title":      "Deferred task",
		"start_at":   futureStart,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create deferredT")
	readJSONResp(t, resp, &deferredT)

	// Default query {} excludes done/cancelled AND future start_at > now
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "default query {}")
	var qres TaskQueryResult
	readJSONResp(t, resp, &qres)
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != activeT.ID {
		t.Fatalf("default query {} got %+v, want only activeT", qres.Tasks)
	}

	// include_closed: true
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"include_closed": true,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "include_closed query")
	readJSONResp(t, resp, &qres)
	if len(qres.Tasks) != 2 {
		t.Fatalf("include_closed len = %d, want 2", len(qres.Tasks))
	}

	// include_deferred: true
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"include_deferred": true,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "include_deferred query")
	readJSONResp(t, resp, &qres)
	if len(qres.Tasks) != 2 {
		t.Fatalf("include_deferred len = %d, want 2", len(qres.Tasks))
	}

	// Timezone boundary: Asia/Shanghai vs UTC on due: "today"
	shLoc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("LoadLocation Asia/Shanghai: %v", err)
	}
	nowSH := now.In(shLoc)
	shStart := time.Date(nowSH.Year(), nowSH.Month(), nowSH.Day(), 0, 0, 0, 0, shLoc)
	shEnd := shStart.AddDate(0, 0, 1)
	utcStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	utcEnd := utcStart.AddDate(0, 0, 1)

	boundaryTS := shStart.Add(2 * time.Hour)
	if !boundaryTS.Before(utcStart) && boundaryTS.Before(utcEnd) {
		boundaryTS = shEnd.Add(-2 * time.Hour)
	}
	boundaryMs := boundaryTS.UnixMilli()

	var tzTask Task
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "QRY",
		"title":      "TZ Boundary Task",
		"due_at":     boundaryMs,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create tzTask")
	readJSONResp(t, resp, &tzTask)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"due": "today",
		"tz":  "Asia/Shanghai",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "due=today tz=Asia/Shanghai")
	readJSONResp(t, resp, &qres)
	foundInSH := false
	for _, tk := range qres.Tasks {
		if tk.ID == tzTask.ID {
			foundInSH = true
		}
	}
	if !foundInSH {
		t.Fatalf("expected tzTask (%s) in Asia/Shanghai today [%s, %s)", boundaryTS.In(shLoc), shStart, shEnd)
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"due": "today",
		"tz":  "UTC",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "due=today tz=UTC")
	readJSONResp(t, resp, &qres)
	for _, tk := range qres.Tasks {
		if tk.ID == tzTask.ID {
			t.Fatalf("tzTask (%s) should NOT be in UTC today [%s, %s)", boundaryTS.UTC(), utcStart, utcEnd)
		}
	}

	// Invalid tz -> 400
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"due": "today",
		"tz":  "Mars/Olympus_Mons",
	}, nil)
	assertStatus(t, resp, http.StatusBadRequest, "invalid tz")
	_ = resp.Body.Close()

	// Invalid status in statuses -> 400 validation_error
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"statuses": []string{"bogus"},
	}, nil)
	assertStatus(t, resp, http.StatusBadRequest, "invalid status in statuses")
	var badStatusProb Problem
	readJSONResp(t, resp, &badStatusProb)
	if badStatusProb.Code != "validation_error" {
		t.Fatalf("invalid status problem code = %q, want validation_error", badStatusProb.Code)
	}

	// FTS5 safe search (zero 500s on tricky inputs + positive matches)
	for _, q := range []string{"TASK-1", "foo-bar", "a:b", `"unclosed`, "AND OR NOT"} {
		resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
			"query": q,
		}, nil)
		assertStatus(t, resp, http.StatusOK, fmt.Sprintf("FTS5 query %q", q))
		readJSONResp(t, resp, &qres)
		if q == "foo-bar" || q == "a:b" || q == "TASK-1" {
			if len(qres.Tasks) != 1 || qres.Tasks[0].ID != activeT.ID {
				t.Fatalf("FTS5 query %q returned %+v, want activeT", q, qres.Tasks)
			}
		}
	}

	// Unknown project_id in query -> 404
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"project_id": "NOPE",
	}, nil)
	assertStatus(t, resp, http.StatusNotFound, "unknown project_id in query")
	_ = resp.Body.Close()

	// Keyset cursor pagination + include=["labels","dependencies","external_refs","subtasks"]
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "QRY", "title": "Page item 3",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create page item 3")
	_ = resp.Body.Close()

	var allIDs []string
	cursor := ""
	pages := 0
	for {
		pages++
		body := map[string]any{
			"project_id":       "QRY",
			"include_closed":   true,
			"include_deferred": true,
			"sort":             "number:asc",
			"limit":            2,
			"include":          []string{"labels", "dependencies", "external_refs", "subtasks"},
		}
		if cursor != "" {
			body["cursor"] = cursor
		}
		resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, body, nil)
		assertStatus(t, resp, http.StatusOK, fmt.Sprintf("paginated query page %d", pages))
		readJSONResp(t, resp, &qres)
		for _, tk := range qres.Tasks {
			allIDs = append(allIDs, tk.ID)
		}
		if !qres.HasMore {
			break
		}
		if qres.NextCursor == "" {
			t.Fatalf("has_more=true but next_cursor is empty")
		}
		cursor = qres.NextCursor
		if pages > 10 {
			t.Fatal("pagination loop exceeded 10 pages")
		}
	}
	if len(allIDs) != 5 {
		t.Fatalf("paginated total = %d, want 5 (%v)", len(allIDs), allIDs)
	}
	seen := map[string]bool{}
	for _, id := range allIDs {
		if seen[id] {
			t.Fatalf("duplicate task %s across pages", id)
		}
		seen[id] = true
	}
}

func TestHTTP_CollaborationTrioCommentsSubtasksBulk(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}
	adaAgent := &actorCreds{Email: "claude@agent.local", Name: "Claude"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "TRIO", "name": "Trio",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create TRIO")
	_ = resp.Body.Close()

	// Subtasks: parent -> child -> grandchild, cycle rejection 422 hierarchy_cycle
	var parent, child, grandchild Task
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "TRIO", "title": "Parent",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create parent")
	readJSONResp(t, resp, &parent)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "TRIO", "parent_task_id": parent.ReadableID, "title": "Child",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create child")
	readJSONResp(t, resp, &child)

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "TRIO", "parent_task_id": child.ReadableID, "title": "Grandchild",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create grandchild")
	readJSONResp(t, resp, &grandchild)

	// Setting parent's parent_task_id to grandchild -> 422 hierarchy_cycle
	resp = doHTTP(t, srv.URL, http.MethodPatch, "/api/v1/tasks/"+parent.ReadableID, ada, map[string]any{
		"parent_task_id": grandchild.ReadableID,
	}, map[string]string{"If-Match": fmt.Sprintf(`"v%d"`, parent.Version)})
	assertStatus(t, resp, http.StatusUnprocessableEntity, "hierarchy cycle")
	var cycProb Problem
	readJSONResp(t, resp, &cycProb)
	if cycProb.Code != "hierarchy_cycle" {
		t.Fatalf("hierarchy cycle code = %q, want hierarchy_cycle", cycProb.Code)
	}

	// top_level_only & include=subtasks
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"project_id":     "TRIO",
		"top_level_only": true,
		"include":        []string{"subtasks"},
	}, nil)
	assertStatus(t, resp, http.StatusOK, "top_level_only query")
	var topRes TaskQueryResult
	readJSONResp(t, resp, &topRes)
	if len(topRes.Tasks) != 1 || topRes.Tasks[0].ID != parent.ID {
		t.Fatalf("top_level_only returned %+v, want only Parent", topRes.Tasks)
	}
	if len(topRes.Tasks[0].Subtasks) != 1 || topRes.Tasks[0].Subtasks[0].ID != child.ID {
		t.Fatalf("expected Parent.Subtasks=[Child], got %+v", topRes.Tasks[0].Subtasks)
	}

	// Comments: create (Idempotency-Key), threaded reply, edit, delete, unified events/query
	cBody := map[string]any{"body": "Initial thought"}
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+parent.ReadableID+"/comments", adaAgent, cBody, map[string]string{
		"Idempotency-Key": "cmt-1",
	})
	assertStatus(t, resp, http.StatusCreated, "create root comment")
	var rootCmt Event
	readJSONResp(t, resp, &rootCmt)
	if rootCmt.Actor == nil || rootCmt.Actor.Handle != "claude" || rootCmt.Actor.Kind != "human" || rootCmt.Actor.Profile != nil || rootCmt.Actor.Via != nil {
		t.Fatalf("expected comment inline 1D claude actor with via=nil, got %+v", rootCmt.Actor)
	}

	// Replay
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+parent.ReadableID+"/comments", adaAgent, cBody, map[string]string{
		"Idempotency-Key": "cmt-1",
	})
	assertStatus(t, resp, http.StatusCreated, "replay comment")
	if resp.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true on comment")
	}
	_ = resp.Body.Close()

	// Threaded reply
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+parent.ReadableID+"/comments", ada, map[string]any{
		"body":            "Threaded reply",
		"parent_event_id": rootCmt.ID,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create threaded reply")
	var replyCmt Event
	readJSONResp(t, resp, &replyCmt)
	if replyCmt.ParentEventID == nil || *replyCmt.ParentEventID != rootCmt.ID {
		t.Fatalf("expected parent_event_id=%d, got %v", rootCmt.ID, replyCmt.ParentEventID)
	}

	// Edit root comment
	resp = doHTTP(t, srv.URL, http.MethodPatch, fmt.Sprintf("/api/v1/tasks/%s/comments/%d", parent.ReadableID, rootCmt.ID), adaAgent, map[string]any{
		"body": "Edited thought",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "edit comment")
	readJSONResp(t, resp, &rootCmt)
	if rootCmt.EditedAt == nil || !strings.Contains(rootCmt.Payload, "Edited thought") {
		t.Fatalf("unexpected edited comment: %+v", rootCmt)
	}

	// Delete reply comment
	resp = doHTTP(t, srv.URL, http.MethodDelete, fmt.Sprintf("/api/v1/tasks/%s/comments/%d", parent.ReadableID, replyCmt.ID), ada, nil, nil)
	assertStatus(t, resp, http.StatusNoContent, "delete comment")
	_ = resp.Body.Close()

	// Unified events/query timeline
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+parent.ReadableID+"/events/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query events timeline")
	var evOut struct {
		Events []Event `json:"events"`
	}
	readJSONResp(t, resp, &evOut)
	var sawEdited, sawDeleted, sawUpdatedAct, sawDeletedAct bool
	for _, ev := range evOut.Events {
		if ev.Actor == nil {
			t.Fatalf("event #%d missing inline actor", ev.ID)
		}
		if ev.ID == rootCmt.ID && ev.EditedAt != nil {
			sawEdited = true
		}
		if ev.ID == replyCmt.ID && ev.DeletedAt != nil && !strings.Contains(ev.Payload, "Threaded reply") {
			sawDeleted = true
		}
		if ev.Type == "comment.updated" {
			sawUpdatedAct = true
		}
		if ev.Type == "comment.deleted" {
			sawDeletedAct = true
		}
	}
	if !sawEdited || !sawDeleted || !sawUpdatedAct || !sawDeletedAct {
		t.Fatalf("timeline flags: edited=%v deleted=%v updAct=%v delAct=%v", sawEdited, sawDeleted, sawUpdatedAct, sawDeletedAct)
	}

	// Bulk create with Idempotency-Key
	bulkCreateBody := map[string]any{
		"tasks": []map[string]any{
			{"project_id": "TRIO", "title": "Bulk 1"},
			{"project_id": "TRIO", "title": "Bulk 2"},
		},
	}
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/bulk/create", ada, bulkCreateBody, map[string]string{
		"Idempotency-Key": "bulk-c-1",
	})
	assertStatus(t, resp, http.StatusOK, "bulk create")
	var bulkRes BulkTaskResponse
	readJSONResp(t, resp, &bulkRes)
	if len(bulkRes.Results) != 2 || !bulkRes.Results[0].OK || !bulkRes.Results[1].OK {
		t.Fatalf("bulk create unexpected: %+v", bulkRes.Results)
	}
	b1 := bulkRes.Results[0].Task
	b2 := bulkRes.Results[1].Task

	// Replay bulk create
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/bulk/create", ada, bulkCreateBody, map[string]string{
		"Idempotency-Key": "bulk-c-1",
	})
	assertStatus(t, resp, http.StatusOK, "replay bulk create")
	if resp.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true on bulk create")
	}
	_ = resp.Body.Close()

	// Add dependency: b2 depends on b1 so bulk/complete on b1 triggers task.unblocked on b2
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+b2.ReadableID+"/dependencies", ada, map[string]any{
		"depends_on": b1.ReadableID,
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "b2 depends_on b1")
	_ = resp.Body.Close()

	// Bulk patch: mixed valid (b1 v1) + stale if_match (b2 v99) -> 412 in one call
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/bulk/patch", ada, map[string]any{
		"items": []map[string]any{
			{"ref": b1.ReadableID, "if_match": "v1", "priority": 3},
			{"ref": b2.ReadableID, "if_match": "v99", "priority": 3},
		},
	}, nil)
	assertStatus(t, resp, http.StatusOK, "bulk patch mixed")
	readJSONResp(t, resp, &bulkRes)
	if len(bulkRes.Results) != 2 {
		t.Fatalf("bulk patch len=%d", len(bulkRes.Results))
	}
	if !bulkRes.Results[0].OK || bulkRes.Results[0].Task.Version != 2 {
		t.Fatalf("bulk patch item[0] failed: %+v", bulkRes.Results[0])
	}
	if bulkRes.Results[1].OK || bulkRes.Results[1].Status != http.StatusPreconditionFailed || bulkRes.Results[1].Error.Current == nil {
		t.Fatalf("bulk patch item[1] expected 412 with current, got: %+v", bulkRes.Results[1])
	}

	// Bulk complete b1 -> emits task.unblocked on b2
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/bulk/complete", ada, map[string]any{
		"items": []map[string]any{
			{"ref": b1.ReadableID, "if_match": "v2"},
		},
	}, nil)
	assertStatus(t, resp, http.StatusOK, "bulk complete b1")
	readJSONResp(t, resp, &bulkRes)
	if !bulkRes.Results[0].OK || bulkRes.Results[0].Task.Status != "done" {
		t.Fatalf("bulk complete item[0] unexpected: %+v", bulkRes.Results[0])
	}

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/"+b2.ReadableID+"/events/query", ada, map[string]any{}, nil)
	assertStatus(t, resp, http.StatusOK, "query b2 events after bulk complete")
	readJSONResp(t, resp, &evOut)
	sawUnblocked := false
	for _, ev := range evOut.Events {
		if ev.Type == "task.unblocked" {
			sawUnblocked = true
		}
	}
	if !sawUnblocked {
		t.Fatalf("expected task.unblocked on b2 after bulk complete, got %+v", evOut.Events)
	}
}

func TestHTTP_ExternalRefsLifecycle(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "REF", "name": "Refs",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create REF")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "REF", "title": "Ref task",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create task")
	var task Task
	readJSONResp(t, resp, &task)

	// Upsert
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs", ada, map[string]any{
		"entity_type":  "task",
		"entity_id":    task.ReadableID,
		"provider":     "github",
		"external_id":  "zealt/todo#42",
		"external_url": "https://github.com/zealt/todo/issues/42",
		"metadata":     map[string]any{"repo": "zealt/todo"},
	}, nil)
	assertStatus(t, resp, http.StatusOK, "upsert external ref")
	var ref ExternalRef
	readJSONResp(t, resp, &ref)
	if ref.EntityID != task.ID || ref.Provider != "github" {
		t.Fatalf("unexpected ref: %+v", ref)
	}

	// Reverse lookup
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs/lookup", ada, map[string]any{
		"provider":    "github",
		"external_id": "zealt/todo#42",
		"entity_type": "task",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "lookup external ref")
	var looked ExternalRef
	readJSONResp(t, resp, &looked)
	if looked.EntityID != task.ID {
		t.Fatalf("lookup entity_id=%s, want %s", looked.EntityID, task.ID)
	}

	// List
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs/query", ada, map[string]any{
		"entity_type": "task",
		"entity_id":   task.ReadableID,
	}, nil)
	assertStatus(t, resp, http.StatusOK, "query external refs")
	var listRes struct {
		ExternalRefs []ExternalRef `json:"external_refs"`
	}
	readJSONResp(t, resp, &listRes)
	if len(listRes.ExternalRefs) != 1 {
		t.Fatalf("len(external_refs) = %d, want 1", len(listRes.ExternalRefs))
	}

	// Delete
	resp = doHTTP(t, srv.URL, http.MethodDelete, "/api/v1/external-refs", ada, map[string]any{
		"entity_type": "task",
		"entity_id":   task.ReadableID,
		"provider":    "github",
		"external_id": "zealt/todo#42",
	}, nil)
	assertStatus(t, resp, http.StatusNoContent, "delete external ref")
	_ = resp.Body.Close()

	// Lookup after delete -> 404
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/external-refs/lookup", ada, map[string]any{
		"provider":    "github",
		"external_id": "zealt/todo#42",
		"entity_type": "task",
	}, nil)
	assertStatus(t, resp, http.StatusNotFound, "lookup after delete")
	_ = resp.Body.Close()
}

func TestHTTP_OpsBackupAndSIGTERMWait503(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	// Seed project + task
	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key": "OPS", "name": "Operations",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create OPS")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "OPS", "title": "Persistent task",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create task")
	var task Task
	readJSONResp(t, resp, &task)

	// 1. Live `convene db backup --db ... --out ...` while daemon is running
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	bakCmd := exec.Command(conveneBin, "db", "backup", "--db", srv.DBPath, "--out", backupPath)
	bakOut, err := bakCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("convene db backup failed: %v\n%s", err, string(bakOut))
	}

	bakDB, err := sql.Open("sqlite", "file:"+backupPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open backup sqlite: %v", err)
	}
	defer bakDB.Close()
	var title string
	if err := bakDB.QueryRow(`SELECT title FROM tasks WHERE id = ?`, task.ID).Scan(&title); err != nil {
		t.Fatalf("query backup sqlite: %v", err)
	}
	if title != "Persistent task" {
		t.Fatalf("backup task title = %q, want Persistent task", title)
	}

	// 2. Hold active POST /api/v1/tasks/{ref}/wait while sending SIGTERM -> 503 shutting_down + Retry-After: 2 + clean exit
	type waitHTTPResult struct {
		status     int
		retryAfter string
		body       []byte
		err        error
	}
	resCh := make(chan waitHTTPResult, 1)
	go func() {
		reqBody, _ := json.Marshal(map[string]any{
			"after":      task.LastEventID,
			"timeout_ms": 20000,
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/tasks/"+task.ReadableID+"/wait", strings.NewReader(string(reqBody)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Actor-Email", ada.Email)
		req.Header.Set("X-Actor-Name", ada.Name)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			resCh <- waitHTTPResult{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := json.Marshal(nil)
		var buf strings.Builder
		tmp := make([]byte, 4096)
		for {
			n, rerr := resp.Body.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
			}
			if rerr != nil {
				break
			}
		}
		_ = b
		resCh <- waitHTTPResult{
			status:     resp.StatusCode,
			retryAfter: resp.Header.Get("Retry-After"),
			body:       []byte(buf.String()),
		}
	}()

	time.Sleep(150 * time.Millisecond)

	stopErr := srv.Stop(syscall.SIGTERM)
	if stopErr != nil {
		t.Fatalf("convene serve Stop(SIGTERM) error = %v (want clean exit 0)\nlogs:\n%s", stopErr, srv.Logs())
	}

	select {
	case wres := <-resCh:
		if wres.err != nil {
			t.Fatalf("in-flight /wait failed with transport error instead of 503: %v", wres.err)
		}
		if wres.status != http.StatusServiceUnavailable {
			t.Fatalf("in-flight /wait status = %d, want 503; body=%s", wres.status, string(wres.body))
		}
		if wres.retryAfter != "2" {
			t.Fatalf("Retry-After = %q, want 2", wres.retryAfter)
		}
		var prob Problem
		if err := json.Unmarshal(wres.body, &prob); err != nil {
			t.Fatalf("decode 503 problem: %v (%s)", err, string(wres.body))
		}
		if prob.Code != "shutting_down" {
			t.Fatalf("503 problem code = %q, want shutting_down", prob.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight /wait 503 response after SIGTERM")
	}
}

func TestHTTP_CrossProcessWaitAndQueryValidation(t *testing.T) {
	srv := startServer(t)
	ada := &actorCreds{Email: "ada@example.com", Name: "Ada"}

	resp := doHTTP(t, srv.URL, http.MethodPost, "/api/v1/projects", ada, map[string]any{
		"key":  "XPW",
		"name": "Cross Proc Wait",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create XPW")
	_ = resp.Body.Close()

	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks", ada, map[string]any{
		"project_id": "XPW",
		"title":      "Wait over HTTP for CLI write",
	}, nil)
	assertStatus(t, resp, http.StatusCreated, "create TASK-1")
	var task Task
	readJSONResp(t, resp, &task)

	// Query validation: negative limit and out-of-range priority -> 400 validation_error.
	for _, body := range []map[string]any{
		{"project_id": "XPW", "limit": -1},
		{"project_id": "XPW", "priorities": []int{-1}},
		{"project_id": "XPW", "priorities": []int{5}},
	} {
		resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, body, nil)
		assertStatus(t, resp, http.StatusBadRequest, fmt.Sprintf("invalid query %+v", body))
		var prob Problem
		readJSONResp(t, resp, &prob)
		if prob.Code != "validation_error" {
			t.Fatalf("query %+v code = %q, want validation_error", body, prob.Code)
		}
	}

	// Query by TASK-1 finds TASK-1 even when title/description don't mention TASK-1.
	resp = doHTTP(t, srv.URL, http.MethodPost, "/api/v1/tasks/query", ada, map[string]any{
		"project_id": "XPW",
		"query":      "TASK-1",
	}, nil)
	assertStatus(t, resp, http.StatusOK, "query TASK-1")
	var qres TaskQueryResult
	readJSONResp(t, resp, &qres)
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != task.ID {
		t.Fatalf("query TASK-1 got %+v, want [%s]", qres.Tasks, task.ID)
	}

	// Hold HTTP POST /api/v1/tasks/TASK-1/wait open on convene serve,
	// 200ms later write a comment via a separate `convene task comment` CLI process directly to SQLite.
	type waitHTTPRes struct {
		res WaitResult
		dur time.Duration
		err error
	}
	waitCh := make(chan waitHTTPRes, 1)
	go func() {
		start := time.Now()
		body, _ := json.Marshal(map[string]any{
			"after":      task.LastEventID,
			"timeout_ms": 5000,
		})
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/api/v1/tasks/"+task.ReadableID+"/wait", strings.NewReader(string(body)))
		if err != nil {
			waitCh <- waitHTTPRes{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Actor-Email", ada.Email)
		req.Header.Set("X-Actor-Name", ada.Name)
		r, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			waitCh <- waitHTTPRes{err: err}
			return
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			waitCh <- waitHTTPRes{err: fmt.Errorf("wait HTTP %d", r.StatusCode)}
			return
		}
		var wr WaitResult
		if err := json.NewDecoder(r.Body).Decode(&wr); err != nil {
			waitCh <- waitHTTPRes{err: err}
			return
		}
		waitCh <- waitHTTPRes{res: wr, dur: time.Since(start)}
	}()

	time.Sleep(200 * time.Millisecond)

	cmd := exec.Command(conveneBin, "--db", srv.DBPath, "task", "comment", task.ReadableID, "--body", "cli-to-http-cross-proc")
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_EMAIL=claude@agent.local",
		"GIT_AUTHOR_NAME=Claude",
		"GIT_COMMITTER_EMAIL=",
		"GIT_COMMITTER_NAME=",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cli comment failed: %v\n%s", err, string(out))
	}

	select {
	case wres := <-waitCh:
		if wres.err != nil {
			t.Fatalf("HTTP cross-proc wait failed: %v", wres.err)
		}
		if wres.dur >= 3*time.Second {
			t.Fatalf("HTTP cross-proc wait took %v, expected wakeup well before 5s timeout", wres.dur)
		}
		if wres.res.Reason != "event" || len(wres.res.Events) == 0 || !strings.Contains(wres.res.Events[0].Payload, "cli-to-http-cross-proc") {
			t.Fatalf("unexpected HTTP cross-proc wait result: %+v", wres.res)
		}
	case <-time.After(4500 * time.Millisecond):
		t.Fatal("timed out waiting for HTTP /wait cross-process wakeup")
	}
}
