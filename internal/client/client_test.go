package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestClientRestoreTaskMultiPageCursor(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()

	var debugBuf bytes.Buffer
	c := client.New(client.Config{
		BaseURL:        ts.URL,
		TailscaleLogin: "alice@example.com",
		TailscaleName:  "Alice",
		DebugRequest:   true,
		DebugWriter:    &debugBuf,
	})

	proj, _, err := c.CreateProject(ctx, client.CreateProjectInput{Key: "PAG", Name: "Pagination"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// Create 205 tasks so TASK-1 (oldest, lowest UUIDv7/created_at) falls onto page 2 of limit=200.
	for _, batchSize := range []int{100, 100, 5} {
		inputs := make([]client.CreateTaskInput, batchSize)
		for i := range inputs {
			inputs[i] = client.CreateTaskInput{ProjectID: proj.ID, Title: "Paged task"}
		}
		res, _, err := c.BulkCreateTasks(ctx, inputs, "")
		if err != nil {
			t.Fatalf("BulkCreateTasks(%d): %v", batchSize, err)
		}
		for _, r := range res.Results {
			if !r.OK {
				t.Fatalf("BulkCreateTasks item failed: %+v", r.Error)
			}
		}
	}

	// Delete TASK-1 (v1 -> v2)
	deleted, _, err := c.DeleteTask(ctx, "TASK-1", "")
	if err != nil || deleted.DeletedAt == nil || deleted.Version != 2 {
		t.Fatalf("DeleteTask(TASK-1) = (%+v, %v)", deleted, err)
	}

	// RestoreTask without explicit ifMatch must follow next_cursor to page 2 and resolve "v2".
	debugBuf.Reset()
	restored, _, err := c.RestoreTask(ctx, "TASK-1", "")
	if err != nil {
		t.Fatalf("RestoreTask(TASK-1) = %v\ndebug:\n%s", err, debugBuf.String())
	}
	if restored.DeletedAt != nil || restored.Version != 3 || restored.ReadableID != "TASK-1" {
		t.Fatalf("unexpected restored task: %+v", restored)
	}

	dbg := debugBuf.String()
	if strings.Count(dbg, "> POST "+ts.URL+"/api/v1/tasks/query") < 2 || !strings.Contains(dbg, `"cursor":`) {
		t.Fatalf("expected multi-page query with cursor in debug log:\n%s", dbg)
	}
}

func TestClientBulkCompleteTasksConcurrentResolution(t *testing.T) {
	// 1. Verify concurrency bounded to <= 8, > 1, and order preserved against a delayed mock server.
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var receivedBulkRefs []string

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/"):
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)

			ref := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", `"v1"`)
			_ = json.NewEncoder(w).Encode(client.Task{
				ID:         ref,
				ReadableID: ref,
				Version:    1,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/bulk/complete":
			var body struct {
				Items []client.BulkCompleteItem `json:"items"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			results := make([]client.BulkItemResult, len(body.Items))
			for i, it := range body.Items {
				receivedBulkRefs = append(receivedBulkRefs, it.Ref+":"+it.IfMatch)
				results[i] = client.BulkItemResult{
					Index:  i,
					OK:     true,
					Status: http.StatusOK,
					Task:   &client.Task{ReadableID: it.Ref, Status: "done", Version: 2},
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(client.BulkTaskResponse{Results: results})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	mc := client.New(client.Config{BaseURL: mockSrv.URL})
	items := make([]client.BulkCompleteItem, 16)
	for i := range items {
		items[i] = client.BulkCompleteItem{Ref: fmt.Sprintf("TASK-%d", i+1)}
	}
	res, _, err := mc.BulkCompleteTasks(context.Background(), items)
	if err != nil {
		t.Fatalf("BulkCompleteTasks mock: %v", err)
	}
	if len(res.Results) != 16 {
		t.Fatalf("len(results) = %d, want 16", len(res.Results))
	}
	if peak := maxInFlight.Load(); peak < 2 || peak > 8 {
		t.Fatalf("peak concurrent GETs = %d, want 2..8", peak)
	}
	for i := range items {
		want := fmt.Sprintf("TASK-%d:\"v1\"", i+1)
		if receivedBulkRefs[i] != want {
			t.Fatalf("receivedBulkRefs[%d] = %q, want %q", i, receivedBulkRefs[i], want)
		}
	}

	// 2. Verify against real server with mixed explicit/omitted if_match.
	ts := newTestServer(t)
	ctx := context.Background()
	c := client.New(client.Config{
		BaseURL:        ts.URL,
		TailscaleLogin: "alice@example.com",
		TailscaleName:  "Alice",
	})
	proj, _, err := c.CreateProject(ctx, client.CreateProjectInput{Key: "BC", Name: "BulkComplete"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	inputs := make([]client.CreateTaskInput, 10)
	for i := range inputs {
		inputs[i] = client.CreateTaskInput{ProjectID: proj.ID, Title: fmt.Sprintf("Item %d", i+1)}
	}
	created, _, err := c.BulkCreateTasks(ctx, inputs, "")
	if err != nil {
		t.Fatalf("BulkCreateTasks: %v", err)
	}
	bulkItems := make([]client.BulkCompleteItem, 10)
	for i, r := range created.Results {
		if i == 0 {
			bulkItems[i] = client.BulkCompleteItem{Ref: r.Task.ReadableID, IfMatch: "v1"}
		} else {
			bulkItems[i] = client.BulkCompleteItem{Ref: r.Task.ReadableID}
		}
	}
	comp, _, err := c.BulkCompleteTasks(ctx, bulkItems)
	if err != nil {
		t.Fatalf("BulkCompleteTasks real: %v", err)
	}
	for i, r := range comp.Results {
		if !r.OK || r.Task.ReadableID != bulkItems[i].Ref || r.Task.Status != "done" {
			t.Fatalf("comp.Results[%d] = %+v", i, r)
		}
	}
}

func TestClientRestoreTaskRepeatedCursorGuard(t *testing.T) {
	var queryCalls atomic.Int32
	var restoreCalled atomic.Bool

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/query":
			n := queryCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			cursor := "cursor-loop"
			if n == 1 {
				cursor = "cursor-1"
			}
			_ = json.NewEncoder(w).Encode(client.TaskQueryResult{
				Tasks:      []client.Task{{ID: fmt.Sprintf("other-%d", n), ReadableID: fmt.Sprintf("TASK-%d", 900+n), Version: 1}},
				HasMore:    true,
				NextCursor: cursor,
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/restore"):
			restoreCalled.Store(true)
			http.Error(w, "should not call restore", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	c := client.New(client.Config{BaseURL: mockSrv.URL})
	_, _, err := c.RestoreTask(context.Background(), "TASK-1", "")
	if err == nil {
		t.Fatal("expected error on repeated cursor, got nil")
	}
	if !strings.Contains(err.Error(), "repeated pagination cursor") {
		t.Fatalf("unexpected error: %v", err)
	}
	if restoreCalled.Load() {
		t.Fatal("RestoreTask should not call /restore when cursor guard trips")
	}
	if got := queryCalls.Load(); got != 3 {
		t.Fatalf("queryCalls = %d, want 3 (initial + cursor-1 + repeated cursor-loop)", got)
	}

	// Also verify QueryTasks error is propagated instead of swallowed.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"code":"internal_error","title":"boom"}`, http.StatusInternalServerError)
	}))
	defer errSrv.Close()
	ec := client.New(client.Config{BaseURL: errSrv.URL})
	_, _, err = ec.RestoreTask(context.Background(), "TASK-1", "")
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected propagated QueryTasks HTTP 500 error, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestClientWaitTaskEventsTimeoutBudget(t *testing.T) {
	var seenRemaining time.Duration
	var hasDeadline bool

	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			dl, ok := r.Context().Deadline()
			hasDeadline = ok
			if ok {
				seenRemaining = time.Until(dl)
			}
			body := `{"reason":"timeout","events":[]}`
			if r.URL.Path == "/healthz" {
				body = `{"status":"ok"}`
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	c := client.New(client.Config{
		BaseURL:    "http://convene.invalid",
		HTTPClient: hc,
	})

	// 1. DoJSON applies 30s default when ctx has no deadline.
	if _, _, err := c.Health(context.Background()); err != nil {
		t.Fatalf("Health: %v", err)
	}
	if !hasDeadline || seenRemaining < 28*time.Second || seenRemaining > 31*time.Second {
		t.Fatalf("Health deadline = (%v, %v), want ~30s", hasDeadline, seenRemaining)
	}

	// 2. WaitTaskEvents with nil timeout_ms -> 30s + 15s = 45s.
	if _, _, err := c.WaitTaskEvents(context.Background(), "TASK-1", 0, nil); err != nil {
		t.Fatalf("WaitTaskEvents(nil): %v", err)
	}
	if !hasDeadline || seenRemaining < 43*time.Second || seenRemaining > 46*time.Second {
		t.Fatalf("WaitTaskEvents(nil) deadline = (%v, %v), want ~45s", hasDeadline, seenRemaining)
	}

	// 3. WaitTaskEvents with timeout_ms=60000 -> 60s + 15s = 75s.
	ms60k := int64(60_000)
	if _, _, err := c.WaitTaskEvents(context.Background(), "TASK-1", 0, &ms60k); err != nil {
		t.Fatalf("WaitTaskEvents(60000): %v", err)
	}
	if !hasDeadline || seenRemaining < 73*time.Second || seenRemaining > 76*time.Second {
		t.Fatalf("WaitTaskEvents(60000) deadline = (%v, %v), want ~75s", hasDeadline, seenRemaining)
	}

	// 4. WaitTaskEvents with timeout_ms=0 -> 30s default.
	ms0 := int64(0)
	if _, _, err := c.WaitTaskEvents(context.Background(), "TASK-1", 0, &ms0); err != nil {
		t.Fatalf("WaitTaskEvents(0): %v", err)
	}
	if !hasDeadline || seenRemaining < 28*time.Second || seenRemaining > 31*time.Second {
		t.Fatalf("WaitTaskEvents(0) deadline = (%v, %v), want ~30s", hasDeadline, seenRemaining)
	}

	// 5. Existing caller deadline is preserved.
	customCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.WaitTaskEvents(customCtx, "TASK-1", 0, &ms60k); err != nil {
		t.Fatalf("WaitTaskEvents(customCtx): %v", err)
	}
	if !hasDeadline || seenRemaining > 6*time.Second {
		t.Fatalf("WaitTaskEvents(customCtx) deadline = (%v, %v), want <= 5s", hasDeadline, seenRemaining)
	}
}
