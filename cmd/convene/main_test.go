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
