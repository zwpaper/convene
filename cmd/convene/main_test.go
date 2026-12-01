package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

func newCLITestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cli-e2e.db")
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

func TestConveneCLIEndToEnd(t *testing.T) {
	ts := newCLITestServer(t)

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{
			"--url", ts.URL,
			"--tailscale-login", "alice@example.com",
			"--tailscale-name", "Alice",
			"--as", "cli-agent",
		}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// health & me & actors
	if code, out, errStr := exec("health"); code != 0 || strings.TrimSpace(out) != "ok" {
		t.Fatalf("health: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("--output", "json", "me"); code != 0 {
		t.Fatalf("me: code=%d out=%q err=%q", code, out, errStr)
	} else {
		var me map[string]any
		if err := json.Unmarshal([]byte(out), &me); err != nil {
			t.Fatalf("me json invalid: %v (%s)", err, out)
		}
	}
	if code, out, errStr := exec("actors"); code != 0 || !strings.Contains(out, "alice/cli-agent") {
		t.Fatalf("actors: code=%d out=%q err=%q", code, out, errStr)
	}

	// project create|list|get|update
	if code, _, errStr := exec("project", "create", "--key", "APP", "--name", "App"); code != 0 {
		t.Fatalf("project create: code=%d err=%q", code, errStr)
	}
	if code, out, _ := exec("project", "list"); code != 0 || !strings.Contains(out, "APP") {
		t.Fatalf("project list: code=%d out=%q", code, out)
	}
	if code, out, _ := exec("project", "get", "APP"); code != 0 || !strings.Contains(out, "App") {
		t.Fatalf("project get: code=%d out=%q", code, out)
	}
	if code, out, _ := exec("project", "update", "APP", "--name", "App V2"); code != 0 || !strings.Contains(out, "App V2") {
		t.Fatalf("project update: code=%d out=%q", code, out)
	}

	// label create|list
	if code, _, errStr := exec("label", "create", "--name", "bug", "--color", "#ff0000"); code != 0 {
		t.Fatalf("label create: code=%d err=%q", code, errStr)
	}
	if code, out, _ := exec("label", "list"); code != 0 || !strings.Contains(out, "bug") {
		t.Fatalf("label list: code=%d out=%q", code, out)
	}

	// task create with --request and --output json
	if code, out, errStr := exec("--request", "--output", "json", "task", "create", "--project", "APP", "--title", "First task", "--label", "bug"); code != 0 {
		t.Fatalf("task create: code=%d err=%q", code, errStr)
	} else {
		if !strings.Contains(errStr, "> POST "+ts.URL+"/api/v1/tasks") {
			t.Fatalf("expected --request output on stderr, got:\n%s", errStr)
		}
		var task map[string]any
		if err := json.Unmarshal([]byte(out), &task); err != nil || task["readable_id"] != "TASK-1" {
			t.Fatalf("task create json output unexpected: err=%v out=%s", err, out)
		}
	}

	if code, _, errStr := exec("task", "create", "--project", "APP", "--title", "Blocker task"); code != 0 {
		t.Fatalf("task 2 create: code=%d err=%q", code, errStr)
	}

	// task query, get, patch (interspersed flags), assign --me, unassign, complete, reopen, move
	if code, out, _ := exec("task", "query", "--project", "APP", "--sort", "number:asc"); code != 0 || !strings.Contains(out, "TASK-1") || !strings.Contains(out, "TASK-2") {
		t.Fatalf("task query: code=%d out=%q", code, out)
	}
	if code, out, _ := exec("task", "get", "TASK-1", "--include", "labels"); code != 0 || !strings.Contains(out, "labels: bug") {
		t.Fatalf("task get: code=%d out=%q", code, out)
	}
	if code, out, errStr := exec("task", "patch", "TASK-1", "--title", "Updated first"); code != 0 || !strings.Contains(out, "Updated first") {
		t.Fatalf("task patch: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "assign", "TASK-1", "--me"); code != 0 || strings.Contains(out, "assignee=-") {
		t.Fatalf("task assign: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "unassign", "TASK-1"); code != 0 || !strings.Contains(out, "assignee=-") {
		t.Fatalf("task unassign: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "complete", "TASK-1"); code != 0 || !strings.Contains(out, "[done]") {
		t.Fatalf("task complete: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "reopen", "TASK-1"); code != 0 || !strings.Contains(out, "[todo]") {
		t.Fatalf("task reopen: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "move", "TASK-1", "--status", "in_progress"); code != 0 || !strings.Contains(out, "[in_progress]") {
		t.Fatalf("task move: code=%d out=%q err=%q", code, out, errStr)
	}

	// labels, deps, comments, events, wait
	if code, out, errStr := exec("task", "label-add", "TASK-1", "urgent"); code != 0 || !strings.Contains(out, "urgent") {
		t.Fatalf("label-add: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, _, errStr := exec("task", "label-rm", "TASK-1", "urgent"); code != 0 {
		t.Fatalf("label-rm: code=%d err=%q", code, errStr)
	}
	if code, _, errStr := exec("task", "dep-add", "TASK-1", "TASK-2"); code != 0 {
		t.Fatalf("dep-add: code=%d err=%q", code, errStr)
	}
	if code, _, errStr := exec("task", "dep-rm", "TASK-1", "TASK-2"); code != 0 {
		t.Fatalf("dep-rm: code=%d err=%q", code, errStr)
	}
	if code, out, errStr := exec("task", "comment", "TASK-1", "--body", "CLI comment"); code != 0 || !strings.Contains(out, "comment.created") {
		t.Fatalf("comment: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("--output", "json", "task", "events", "TASK-1", "--after", "0"); code != 0 {
		t.Fatalf("events: code=%d err=%q", code, errStr)
	} else {
		var evRes struct {
			Events []struct {
				ID int64 `json:"id"`
			} `json:"events"`
		}
		if err := json.Unmarshal([]byte(out), &evRes); err != nil || len(evRes.Events) == 0 {
			t.Fatalf("events parse: err=%v out=%s", err, out)
		}
		lastID := evRes.Events[len(evRes.Events)-1].ID

		// wait hit -> exit 0
		if code, _, errStr := exec("task", "wait", "TASK-1", "--after", "0", "--timeout-ms", "0"); code != 0 {
			t.Fatalf("wait hit exit code = %d, want 0 (err=%q)", code, errStr)
		}
		// wait timeout -> exit 2
		if code, out, errStr := exec("task", "wait", "TASK-1", "--after", itoa64(lastID), "--timeout-ms", "0"); code != 2 || strings.TrimSpace(out) != "timeout" {
			t.Fatalf("wait timeout = (code=%d, out=%q, err=%q), want code=2", code, out, errStr)
		}
	}

	// ref upsert & lookup
	if code, out, errStr := exec("ref", "upsert", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "github", "--external-id", "org/repo#1"); code != 0 || !strings.Contains(out, "github:org/repo#1") {
		t.Fatalf("ref upsert: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("ref", "lookup", "--provider", "github", "--external-id", "org/repo#1"); code != 0 || !strings.Contains(out, "github:org/repo#1") {
		t.Fatalf("ref lookup: code=%d out=%q err=%q", code, out, errStr)
	}

	// delete task
	if code, out, errStr := exec("task", "delete", "TASK-2"); code != 0 || !strings.Contains(out, "deleted TASK-2") {
		t.Fatalf("task delete: code=%d out=%q err=%q", code, out, errStr)
	}
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestCLIOptBoolFlagsBlockedAndArchived(t *testing.T) {
	ts := newCLITestServer(t)

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{
			"--url", ts.URL,
			"--tailscale-login", "alice@example.com",
			"--tailscale-name", "Alice",
			"--output", "json",
		}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, _, errStr := exec("project", "create", "--key", "BOOL", "--name", "Bool Test"); code != 0 {
		t.Fatalf("project create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "BOOL", "--title", "Open"); code != 0 {
		t.Fatalf("task 1 create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "BOOL", "--title", "Blocked"); code != 0 {
		t.Fatalf("task 2 create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "dep-add", "TASK-2", "TASK-1"); code != 0 {
		t.Fatalf("dep-add: %d %s", code, errStr)
	}

	// Verify all 5 forms of --blocked: false, true, =false, =true, bare --blocked.
	for _, tc := range []struct {
		name     string
		args     []string
		wantID   string
		wantZero bool
	}{
		{name: "--blocked false", args: []string{"task", "query", "--project", "BOOL", "--blocked", "false"}, wantID: "TASK-1"},
		{name: "--blocked=false", args: []string{"task", "query", "--project", "BOOL", "--blocked=false"}, wantID: "TASK-1"},
		{name: "--blocked true", args: []string{"task", "query", "--project", "BOOL", "--blocked", "true"}, wantID: "TASK-2"},
		{name: "--blocked=true", args: []string{"task", "query", "--project", "BOOL", "--blocked=true"}, wantID: "TASK-2"},
		{name: "bare --blocked", args: []string{"task", "query", "--project", "BOOL", "--blocked"}, wantID: "TASK-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errStr := exec(tc.args...)
			if code != 0 {
				t.Fatalf("%v failed: code=%d err=%q", tc.args, code, errStr)
			}
			var res struct {
				Tasks []struct {
					ReadableID string `json:"readable_id"`
				} `json:"tasks"`
			}
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				t.Fatalf("unmarshal: %v (%s)", err, out)
			}
			if len(res.Tasks) != 1 || res.Tasks[0].ReadableID != tc.wantID {
				t.Fatalf("%v got tasks %+v, want [%s]", tc.args, res.Tasks, tc.wantID)
			}
		})
	}

	// Verify all 5 forms of --archived on project update without dropping positional "BOOL" or "false".
	for _, tc := range []struct {
		name         string
		args         []string
		wantArchived bool
	}{
		{name: "bare --archived", args: []string{"project", "update", "--archived", "BOOL"}, wantArchived: true},
		{name: "--archived false", args: []string{"project", "update", "--archived", "false", "BOOL"}, wantArchived: false},
		{name: "--archived true", args: []string{"project", "update", "BOOL", "--archived", "true"}, wantArchived: true},
		{name: "--archived=false", args: []string{"project", "update", "BOOL", "--archived=false"}, wantArchived: false},
		{name: "--archived=true", args: []string{"project", "update", "BOOL", "--archived=true"}, wantArchived: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errStr := exec(tc.args...)
			if code != 0 {
				t.Fatalf("%v failed: code=%d err=%q", tc.args, code, errStr)
			}
			var proj struct {
				Key        string `json:"key"`
				ArchivedAt *int64 `json:"archived_at"`
			}
			if err := json.Unmarshal([]byte(out), &proj); err != nil {
				t.Fatalf("unmarshal: %v (%s)", err, out)
			}
			if proj.Key != "BOOL" || (proj.ArchivedAt != nil) != tc.wantArchived {
				t.Fatalf("%v got %+v, want archived=%v", tc.args, proj, tc.wantArchived)
			}
		})
	}
}

func TestConveneCLIV12Commands(t *testing.T) {
	ts := newCLITestServer(t)

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{
			"--url", ts.URL,
			"--tailscale-login", "alice@example.com",
			"--tailscale-name", "Alice",
		}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, _, errStr := exec("project", "create", "--key", "V12", "--name", "V12"); code != 0 {
		t.Fatalf("project create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("label", "create", "--name", "old"); code != 0 {
		t.Fatalf("label create: %d %s", code, errStr)
	}
	if code, out, errStr := exec("label", "update", "old", "--name", "renamed", "--color", "#112233"); code != 0 || !strings.Contains(out, "renamed") {
		t.Fatalf("label update: %d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("label", "delete", "renamed"); code != 0 || !strings.Contains(out, "deleted label") {
		t.Fatalf("label delete: %d out=%q err=%q", code, out, errStr)
	}

	// Parent & subtask creation + query flags (--parent, --top-level-only, --tz, --include-closed, --include-deferred, --include-deleted, --ready, --include).
	if code, _, errStr := exec("task", "create", "--project", "V12", "--title", "Parent"); code != 0 {
		t.Fatalf("create parent: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "V12", "--parent", "TASK-1", "--title", "Child"); code != 0 {
		t.Fatalf("create child: %d %s", code, errStr)
	}
	if code, out, errStr := exec("task", "query", "--project", "V12", "--top-level-only", "--tz", "UTC", "--ready", "true", "--include", "subtasks"); code != 0 || !strings.Contains(out, "TASK-1") || strings.Contains(out, "TASK-2") {
		t.Fatalf("query top-level-only: %d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "query", "--parent", "TASK-1"); code != 0 || !strings.Contains(out, "TASK-2") {
		t.Fatalf("query --parent: %d out=%q err=%q", code, out, errStr)
	}

	// Comment reply, edit, delete
	if code, out, errStr := exec("--output", "json", "task", "comment", "TASK-1", "--body", "Root"); code != 0 {
		t.Fatalf("comment: %d %s", code, errStr)
	} else {
		var ev struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal([]byte(out), &ev)
		if code, out2, errStr := exec("task", "comment", "TASK-1", "--body", "Reply", "--parent-event-id", itoa64(ev.ID)); code != 0 || !strings.Contains(out2, "comment.created") {
			t.Fatalf("comment reply: %d out=%q err=%q", code, out2, errStr)
		}
		if code, out2, errStr := exec("task", "comment-edit", "TASK-1", itoa64(ev.ID), "--body", "Edited"); code != 0 || !strings.Contains(out2, "Edited") {
			t.Fatalf("comment-edit: %d out=%q err=%q", code, out2, errStr)
		}
		if code, out2, errStr := exec("task", "comment-delete", "TASK-1", itoa64(ev.ID)); code != 0 || !strings.Contains(out2, "deleted comment") {
			t.Fatalf("comment-delete: %d out=%q err=%q", code, out2, errStr)
		}
	}

	// Delete + query --include-deleted + restore
	if code, _, errStr := exec("task", "delete", "TASK-2"); code != 0 {
		t.Fatalf("task delete: %d %s", code, errStr)
	}
	if code, out, errStr := exec("task", "query", "--project", "V12", "--include-deleted"); code != 0 || !strings.Contains(out, "TASK-2") {
		t.Fatalf("query --include-deleted: %d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "restore", "TASK-2", "--if-match", "v2"); code != 0 || !strings.Contains(out, "v3") {
		t.Fatalf("task restore: %d out=%q err=%q", code, out, errStr)
	}

	// Bulk complete
	if code, out, errStr := exec("task", "bulk-complete", "TASK-1:v1", "TASK-2"); code != 0 || !strings.Contains(out, "ok TASK-1") || !strings.Contains(out, "ok TASK-2") {
		t.Fatalf("task bulk-complete: %d out=%q err=%q", code, out, errStr)
	}

	// Query --include-closed sees completed tasks
	if code, out, errStr := exec("task", "query", "--project", "V12", "--include-closed"); code != 0 || !strings.Contains(out, "TASK-1") {
		t.Fatalf("query --include-closed: %d out=%q err=%q", code, out, errStr)
	}

	// Ref list & delete
	if code, _, errStr := exec("ref", "upsert", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "gh", "--external-id", "10"); code != 0 {
		t.Fatalf("ref upsert: %d %s", code, errStr)
	}
	if code, out, errStr := exec("ref", "list", "--entity-type", "task", "--entity-id", "TASK-1"); code != 0 || !strings.Contains(out, "gh:10") {
		t.Fatalf("ref list: %d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("ref", "delete", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "gh", "--external-id", "10"); code != 0 || !strings.Contains(out, "deleted ref") {
		t.Fatalf("ref delete: %d out=%q err=%q", code, out, errStr)
	}

	// Project delete
	if code, out, errStr := exec("project", "delete", "V12"); code != 0 || !strings.Contains(out, "deleted project V12") {
		t.Fatalf("project delete: %d out=%q err=%q", code, out, errStr)
	}
}
