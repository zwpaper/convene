package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/client"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "client.db")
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
	api := httpapi.NewServer(st, svc, identity.Config{Tailscale: true})
	ts := httptest.NewServer(api)
	t.Cleanup(func() {
		ts.Close()
		_ = st.Close()
	})
	return ts
}

func TestClientDebugRequestAutoIfMatchAndWaitExitCode(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	var debugBuf bytes.Buffer
	c := client.New(client.Config{
		BaseURL:        ts.URL,
		Profile:        "coder-1",
		TailscaleLogin: "alice@example.com",
		TailscaleName:  "Alice",
		DebugRequest:   true,
		DebugWriter:    &debugBuf,
	})

	hz, _, err := c.Health(ctx)
	if err != nil || hz.Status != "ok" {
		t.Fatalf("Health = (%+v, %v)", hz, err)
	}

	me, _, err := c.Me(ctx)
	if err != nil || me.Actor.Handle != "alice/coder-1" {
		t.Fatalf("Me = (%+v, %v)", me, err)
	}

	proj, _, err := c.CreateProject(ctx, client.CreateProjectInput{
		Key:  "CLI",
		Name: "CLI Project",
	})
	if err != nil || proj.Key != "CLI" {
		t.Fatalf("CreateProject = (%+v, %v)", proj, err)
	}

	// Verify DebugRequest output printed method, URL, headers, and indented JSON body.
	dbg := debugBuf.String()
	if !strings.Contains(dbg, "> POST "+ts.URL+"/api/v1/projects") ||
		!strings.Contains(dbg, "> X-Actor-Profile: coder-1") ||
		!strings.Contains(dbg, "> Tailscale-User-Login: alice@example.com") ||
		!strings.Contains(dbg, `"key": "CLI"`) {
		t.Fatalf("unexpected debug request output:\n%s", dbg)
	}

	// Create task with idempotency key and verify raw JSON response.
	task, rawTask, err := c.CreateTask(ctx, client.CreateTaskInput{
		ProjectID: "CLI",
		Title:     "Test auto If-Match",
	}, "cli-idem-1")
	if err != nil || task.ReadableID != "TASK-1" {
		t.Fatalf("CreateTask = (%+v, %v)", task, err)
	}
	if !json.Valid(rawTask.Body) || rawTask.ETag != `"v1"` {
		t.Fatalf("unexpected raw task response: etag=%q body=%s", rawTask.ETag, string(rawTask.Body))
	}

	// Auto If-Match: PatchTask with empty ifMatch fetches GET ETag and updates to v2!
	debugBuf.Reset()
	patched, _, err := c.PatchTask(ctx, "TASK-1", "", map[string]any{
		"status": "in_progress",
	})
	if err != nil {
		t.Fatalf("PatchTask auto If-Match: %v", err)
	}
	if patched.Version != 2 || patched.Status != "in_progress" {
		t.Fatalf("unexpected patched task: %+v", patched)
	}
	if !strings.Contains(debugBuf.String(), "> GET "+ts.URL+"/api/v1/tasks/TASK-1") ||
		!strings.Contains(debugBuf.String(), `> If-Match: "v1"`) {
		t.Fatalf("expected auto GET + If-Match in debug log:\n%s", debugBuf.String())
	}

	// CompleteTask with auto If-Match advances v2 -> v3.
	completed, _, err := c.CompleteTask(ctx, "TASK-1", "")
	if err != nil || completed.Version != 3 || completed.Status != "done" {
		t.Fatalf("CompleteTask = (%+v, %v)", completed, err)
	}

	// Stale explicit If-Match -> 412 conflict error.
	_, _, err = c.ReopenTask(ctx, "TASK-1", "v1", "todo")
	if !client.IsConflictError(err) {
		t.Fatalf("expected 412 conflict error, got %v", err)
	}

	// ReopenTask with normalized "3" -> v4.
	reopened, _, err := c.ReopenTask(ctx, "TASK-1", "3", "todo")
	if err != nil || reopened.Version != 4 || reopened.Status != "todo" {
		t.Fatalf("ReopenTask = (%+v, %v)", reopened, err)
	}

	// WaitTaskEvents: hit (after=0, timeout_ms=0) -> exit code 0.
	zero := int64(0)
	waitHit, _, err := c.WaitTaskEvents(ctx, "TASK-1", 0, &zero)
	if code := client.WaitExitCode(waitHit, err); code != 0 || waitHit.Reason != "event" {
		t.Fatalf("Wait hit = (code=%d, res=%+v, err=%v)", code, waitHit, err)
	}

	// WaitTaskEvents: miss (after=lastEventID, timeout_ms=0) -> exit code 2.
	lastID := waitHit.Events[len(waitHit.Events)-1].ID
	waitMiss, _, err := c.WaitTaskEvents(ctx, "TASK-1", lastID, &zero)
	if code := client.WaitExitCode(waitMiss, err); code != 2 || waitMiss.Reason != "timeout" {
		t.Fatalf("Wait miss = (code=%d, res=%+v, err=%v)", code, waitMiss, err)
	}

	// WaitTaskEvents: error -> exit code 1.
	_, _, errWaitErr := c.WaitTaskEvents(ctx, "TASK-999", 0, &zero)
	if code := client.WaitExitCode(client.WaitResult{}, errWaitErr); code != 1 {
		t.Fatalf("Wait error exit code = %d, want 1", code)
	}
}

func TestClientV12Endpoints(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	c := client.New(client.Config{
		BaseURL:        ts.URL,
		Profile:        "worker",
		TailscaleLogin: "alice@example.com",
		TailscaleName:  "Alice",
	})

	proj, _, err := c.CreateProject(ctx, client.CreateProjectInput{Key: "V12", Name: "V12"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Labels update + delete
	lbl, _, err := c.CreateLabel(ctx, "ops", nil)
	if err != nil {
		t.Fatalf("CreateLabel: %v", err)
	}
	lblUpdated, _, err := c.UpdateLabel(ctx, lbl.ID, map[string]any{"name": "infra", "color": "#123456"})
	if err != nil || lblUpdated.Name != "infra" {
		t.Fatalf("UpdateLabel = (%+v, %v)", lblUpdated, err)
	}

	// Bulk create + bulk patch + bulk complete
	bulkCreated, _, err := c.BulkCreateTasks(ctx, []client.CreateTaskInput{
		{ProjectID: proj.ID, Title: "Parent"},
		{ProjectID: proj.ID, Title: "Child"},
	}, "client-bulk-1")
	if err != nil || len(bulkCreated.Results) != 2 || !bulkCreated.Results[0].OK || !bulkCreated.Results[1].OK {
		t.Fatalf("BulkCreateTasks = (%+v, %v)", bulkCreated, err)
	}
	t1 := bulkCreated.Results[0].Task
	t2 := bulkCreated.Results[1].Task
	if t1.CreatedByActor == nil || t1.CreatedByActor.Via == nil || *t1.CreatedByActor.Via != "alice" || t1.LastEventID <= 0 {
		t.Fatalf("expected ActorSummary with via=alice and LastEventID > 0, got %+v", t1)
	}

	patched, _, err := c.BulkPatchTasks(ctx, []map[string]any{
		{"ref": t2.ReadableID, "if_match": "v1", "parent_task_id": t1.ReadableID},
	})
	if err != nil || !patched.Results[0].OK || patched.Results[0].Task.ParentTaskID == nil {
		t.Fatalf("BulkPatchTasks = (%+v, %v)", patched, err)
	}

	// Comment + reply + edit + delete
	c1, _, err := c.AddComment(ctx, t1.ReadableID, "Root", "")
	if err != nil || c1.Actor == nil || c1.Actor.Via == nil {
		t.Fatalf("AddComment = (%+v, %v)", c1, err)
	}
	c2, _, err := c.AddCommentReply(ctx, t1.ReadableID, "Reply", &c1.ID, "")
	if err != nil || c2.ParentEventID == nil || *c2.ParentEventID != c1.ID {
		t.Fatalf("AddCommentReply = (%+v, %v)", c2, err)
	}
	c1Edited, _, err := c.UpdateComment(ctx, t1.ReadableID, c1.ID, "Root edited")
	if err != nil || c1Edited.EditedAt == nil {
		t.Fatalf("UpdateComment = (%+v, %v)", c1Edited, err)
	}
	if _, err := c.DeleteComment(ctx, t1.ReadableID, c1.ID); err != nil {
		t.Fatalf("DeleteComment: %v", err)
	}

	// Soft-delete + restore
	if _, _, err := c.DeleteTask(ctx, t2.ReadableID, "v2"); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	restored, _, err := c.RestoreTask(ctx, t2.ReadableID, "")
	if err != nil || restored.DeletedAt != nil || restored.Version != 4 {
		t.Fatalf("RestoreTask = (%+v, %v)", restored, err)
	}

	// Bulk complete
	comp, _, err := c.BulkCompleteTasks(ctx, []client.BulkCompleteItem{
		{Ref: t1.ReadableID},
		{Ref: t2.ReadableID},
	})
	if err != nil || !comp.Results[0].OK || !comp.Results[1].OK {
		t.Fatalf("BulkCompleteTasks = (%+v, %v)", comp, err)
	}

	// External refs list + delete
	if _, _, err := c.UpsertExternalRef(ctx, client.UpsertExternalRefInput{
		EntityType: "task", EntityID: t1.ReadableID, Provider: "gh", ExternalID: "1",
	}); err != nil {
		t.Fatalf("UpsertExternalRef: %v", err)
	}
	refs, _, err := c.ListExternalRefs(ctx, "task", t1.ReadableID)
	if err != nil || len(refs) != 1 {
		t.Fatalf("ListExternalRefs = (%+v, %v)", refs, err)
	}
	if _, err := c.DeleteExternalRef(ctx, "task", t1.ReadableID, "gh", "1"); err != nil {
		t.Fatalf("DeleteExternalRef: %v", err)
	}

	// Delete label & project
	if _, err := c.DeleteLabel(ctx, lblUpdated.ID); err != nil {
		t.Fatalf("DeleteLabel: %v", err)
	}
	if _, err := c.DeleteProject(ctx, proj.Key); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
}
