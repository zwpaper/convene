package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

func TestResolveDBPathDiscovery(t *testing.T) {
	// 1. Explicit --db wins over everything.
	got, err := resolveDBPath("/tmp/explicit.db", "/tmp")
	if err != nil || got != "/tmp/explicit.db" {
		t.Fatalf("explicit db = (%q, %v), want /tmp/explicit.db", got, err)
	}

	// 2. CONVENE_DB env var wins when --db is empty.
	t.Setenv("CONVENE_DB", "/tmp/from-env.db")
	got, err = resolveDBPath("", "/tmp")
	if err != nil || got != "/tmp/from-env.db" {
		t.Fatalf("env db = (%q, %v), want /tmp/from-env.db", got, err)
	}
	t.Setenv("CONVENE_DB", "")

	// 3. Walk up parent directories looking for .convene/convene.db.
	root := t.TempDir()
	conveneDir := filepath.Join(root, ".convene")
	if err := os.MkdirAll(conveneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	expectedDB := filepath.Join(conveneDir, "convene.db")
	if err := os.WriteFile(expectedDB, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = resolveDBPath("", nested)
	if err != nil {
		t.Fatalf("walk-up resolveDBPath err: %v", err)
	}
	// Resolve symlinks on macOS /var -> /private/var if needed.
	if filepath.Clean(got) != filepath.Clean(expectedDB) {
		t.Fatalf("walk-up db = %q, want %q", got, expectedDB)
	}

	// 4. Fallback to ~/.convene/convene.db when not found.
	emptyDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	got, err = resolveDBPath("", emptyDir)
	if err != nil {
		t.Fatalf("fallback resolveDBPath err: %v", err)
	}
	wantHomeDB := filepath.Join(homeDir, ".convene", "convene.db")
	if got != wantHomeDB {
		t.Fatalf("fallback db = %q, want %q", got, wantHomeDB)
	}
}

func TestConveneCLIDirectSQLiteLifecycle(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")
	t.Setenv("GIT_COMMITTER_EMAIL", "")
	t.Setenv("GIT_COMMITTER_NAME", "")

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{
			"--cwd", workDir,
		}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	// init creates .convene/convene.db and optional project idempotently.
	if code, out, errStr := exec("init", "--project", "APP", "--name", "App"); code != 0 {
		t.Fatalf("init: code=%d out=%q err=%q", code, out, errStr)
	} else {
		wantDB := filepath.Join(workDir, ".convene", "convene.db")
		if strings.TrimSpace(out) != wantDB {
			t.Fatalf("init out = %q, want %q", strings.TrimSpace(out), wantDB)
		}
	}
	// Second init is idempotent.
	if code, out, errStr := exec("init", "--project", "APP", "--name", "App"); code != 0 {
		t.Fatalf("second init: code=%d out=%q err=%q", code, out, errStr)
	}

	// Discovery from nested subdirectory works without --db.
	subDir := filepath.Join(workDir, "pkg", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	{
		var out, errBuf bytes.Buffer
		if code := run([]string{"--cwd", subDir, "me"}, &out, &errBuf); code != 0 {
			t.Fatalf("me text from subdir: code=%d err=%q", code, errBuf.String())
		} else if !strings.Contains(out.String(), "actor=alice") || strings.Contains(out.String(), "kind=") {
			t.Fatalf("me text unexpected: %q", out.String())
		}
	}
	var alicePrincipalID, aliceActorID string
	{
		var out, errBuf bytes.Buffer
		if code := run([]string{"--cwd", subDir, "--json", "me"}, &out, &errBuf); code != 0 {
			t.Fatalf("me from subdir: code=%d err=%q", code, errBuf.String())
		} else {
			var me struct {
				Actor     sqlcgen.Actor     `json:"actor"`
				Principal sqlcgen.Principal `json:"principal"`
			}
			if err := json.Unmarshal(out.Bytes(), &me); err != nil {
				t.Fatalf("me json invalid: %v (%s)", err, out.String())
			}
			if me.Principal.Source != "local" || me.Principal.Kind != "human" || me.Principal.ExternalID != "alice@example.com" || me.Actor.Profile != nil || me.Actor.Handle != "alice" || me.Actor.DisplayName != "Alice" {
				t.Fatalf("unexpected me: %+v", me)
			}
			alicePrincipalID = me.Principal.ID
			aliceActorID = me.Actor.ID
		}
	}

	// Switching users via GIT_AUTHOR_NAME + GIT_AUTHOR_EMAIL creates a distinct local user.
	t.Setenv("GIT_AUTHOR_EMAIL", "bob@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Bob Builder")
	if code, out, errStr := exec("--json", "me"); code != 0 {
		t.Fatalf("me as bob: code=%d err=%q", code, errStr)
	} else {
		var me struct {
			Actor     sqlcgen.Actor     `json:"actor"`
			Principal sqlcgen.Principal `json:"principal"`
		}
		if err := json.Unmarshal([]byte(out), &me); err != nil {
			t.Fatalf("bob me json invalid: %v (%s)", err, out)
		}
		if me.Principal.Kind != "human" || me.Principal.ExternalID != "bob@example.com" || me.Actor.Handle != "bob" || me.Actor.DisplayName != "Bob Builder" {
			t.Fatalf("unexpected bob me: %+v", me)
		}
		if me.Principal.ID == alicePrincipalID || me.Actor.ID == aliceActorID {
			t.Fatalf("expected distinct principal & actor IDs when switching Git user")
		}
	}

	if code, out, errStr := exec("actors"); code != 0 || !strings.Contains(out, "alice") || !strings.Contains(out, "bob") {
		t.Fatalf("actors: code=%d out=%q err=%q", code, out, errStr)
	}

	// project list|get|update
	if code, out, _ := exec("project", "list"); code != 0 || !strings.Contains(out, "APP") {
		t.Fatalf("project list: code=%d out=%q", code, out)
	}
	if code, out, _ := exec("project", "get", "APP"); code != 0 || !strings.Contains(out, "App") {
		t.Fatalf("project get: code=%d out=%q", code, out)
	}
	if code, out, _ := exec("project", "update", "APP", "--name", "App V2"); code != 0 || !strings.Contains(out, "App V2") {
		t.Fatalf("project update: code=%d out=%q", code, out)
	}

	// label create|list|update|delete
	if code, _, errStr := exec("label", "create", "--name", "bug", "--color", "#ff0000"); code != 0 {
		t.Fatalf("label create: code=%d err=%q", code, errStr)
	}
	if code, out, _ := exec("label", "list"); code != 0 || !strings.Contains(out, "bug") {
		t.Fatalf("label list: code=%d out=%q", code, out)
	}

	// task create with --json
	if code, out, errStr := exec("--json", "task", "create", "--project", "APP", "--title", "First task", "--label", "bug"); code != 0 {
		t.Fatalf("task create: code=%d err=%q", code, errStr)
	} else {
		var task map[string]any
		if err := json.Unmarshal([]byte(out), &task); err != nil || task["readable_id"] != "TASK-1" {
			t.Fatalf("task create json output unexpected: err=%v out=%s", err, out)
		}
	}

	if code, _, errStr := exec("task", "create", "--project", "APP", "--title", "Blocker task", "--status", "in_progress"); code != 0 {
		t.Fatalf("task 2 create: code=%d err=%q", code, errStr)
	}

	// task list alias, shorthand `task 1`, `task --json 1`, `task edit` alias
	if code, out, _ := exec("task", "list", "--project", "APP", "--sort", "number:asc"); code != 0 || !strings.Contains(out, "TASK-1") || !strings.Contains(out, "TASK-2") {
		t.Fatalf("task list: code=%d out=%q", code, out)
	}
	if code, out, errStr := exec("task", "1", "--include", "labels"); code != 0 || !strings.Contains(out, "TASK-1") || !strings.Contains(out, "labels: bug") {
		t.Fatalf("task 1 shorthand: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "--json", "1"); code != 0 || !strings.Contains(out, `"readable_id": "TASK-1"`) {
		t.Fatalf("task --json 1: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "edit", "1", "--title", "Updated first"); code != 0 || !strings.Contains(out, "Updated first") {
		t.Fatalf("task edit: code=%d out=%q err=%q", code, out, errStr)
	}

	// board command renders grouped Kanban columns
	if code, out, errStr := exec("board", "--project", "APP"); code != 0 ||
		!strings.Contains(out, "== Backlog") ||
		!strings.Contains(out, "== Todo") ||
		!strings.Contains(out, "== In Progress") ||
		!strings.Contains(out, "== Done") ||
		!strings.Contains(out, "Updated first") ||
		!strings.Contains(out, "Blocker task") {
		t.Fatalf("board: code=%d err=%q out:\n%s", code, errStr, out)
	}

	// assign, unassign, complete, reopen, move, delete, restore
	if code, out, errStr := exec("task", "assign", "TASK-1", "--me"); code != 0 || strings.Contains(out, "assignee=-") {
		t.Fatalf("task assign: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "unassign", "TASK-1"); code != 0 || !strings.Contains(out, "assignee=-") {
		t.Fatalf("task unassign: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "complete", "TASK-1"); code != 0 || !strings.Contains(out, "[done]") {
		t.Fatalf("task complete: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("board", "--project", "APP", "--include-closed"); code != 0 || !strings.Contains(out, "== Done (1) ==") {
		t.Fatalf("board --include-closed: code=%d err=%q out:\n%s", code, errStr, out)
	}
	if code, out, errStr := exec("task", "reopen", "TASK-1"); code != 0 || !strings.Contains(out, "[todo]") {
		t.Fatalf("task reopen: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "move", "TASK-1", "--status", "in_progress"); code != 0 || !strings.Contains(out, "[in_progress]") {
		t.Fatalf("task move: code=%d out=%q err=%q", code, out, errStr)
	}

	// delete + restore (auto-resolving version without --if-match)
	if code, out, errStr := exec("task", "delete", "TASK-2"); code != 0 || !strings.Contains(out, "deleted TASK-2") {
		t.Fatalf("task delete: code=%d out=%q err=%q", code, out, errStr)
	}
	if code, out, errStr := exec("task", "restore", "TASK-2"); code != 0 || !strings.Contains(out, "TASK-2") {
		t.Fatalf("task restore: code=%d out=%q err=%q", code, out, errStr)
	}

	// db backup
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if code, out, errStr := exec("db", "backup", "--out", backupPath); code != 0 || !strings.Contains(out, backupPath) {
		t.Fatalf("db backup: code=%d out=%q err=%q", code, out, errStr)
	}
	bakDB, err := sql.Open("sqlite", "file:"+backupPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open backup sqlite: %v", err)
	}
	defer bakDB.Close()
	var count int
	if err := bakDB.QueryRow(`SELECT COUNT(*) FROM tasks WHERE deleted_at IS NULL`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("backup task count = %d, err=%v", count, err)
	}
}

func TestCLIOptBoolFlagsBlockedAndArchived(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bool.db")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{
			"--db", dbPath,
			"--json",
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

	for _, tc := range []struct {
		name   string
		args   []string
		wantID string
	}{
		{name: "--blocked false", args: []string{"task", "query", "--project", "BOOL", "--blocked", "false"}, wantID: "TASK-1"},
		{name: "--blocked 0", args: []string{"task", "list", "--project", "BOOL", "--blocked", "0"}, wantID: "TASK-1"},
		{name: "--blocked=false", args: []string{"task", "query", "--project", "BOOL", "--blocked=false"}, wantID: "TASK-1"},
		{name: "--blocked true", args: []string{"task", "query", "--project", "BOOL", "--blocked", "true"}, wantID: "TASK-2"},
		{name: "--blocked 1", args: []string{"task", "list", "--project", "BOOL", "--blocked", "1"}, wantID: "TASK-2"},
		{name: "--blocked=true", args: []string{"task", "query", "--project", "BOOL", "--blocked=true"}, wantID: "TASK-2"},
		{name: "bare --blocked", args: []string{"task", "query", "--project", "BOOL", "--blocked"}, wantID: "TASK-2"},
		{name: "bare --blocked before flag", args: []string{"task", "list", "--blocked", "--project", "BOOL"}, wantID: "TASK-2"},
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

	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "--blocked bogus", args: []string{"task", "list", "--project", "BOOL", "--blocked", "bogus"}},
		{name: "--archived bogus", args: []string{"project", "update", "BOOL", "--archived", "bogus"}},
		{name: "--archived followed by positional", args: []string{"project", "update", "--archived", "BOOL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, errStr := exec(tc.args...)
			if code != 2 {
				t.Fatalf("%v got code=%d, want 2 (err=%q)", tc.args, code, errStr)
			}
			var errObj map[string]string
			if err := json.Unmarshal([]byte(errStr), &errObj); err != nil || errObj["code"] != "flag_error" {
				t.Fatalf("%v stderr = %q, want JSON flag_error (unmarshal err=%v)", tc.args, errStr, err)
			}
		})
	}

	for _, tc := range []struct {
		name         string
		args         []string
		wantArchived bool
	}{
		{name: "bare --archived at end", args: []string{"project", "update", "BOOL", "--archived"}, wantArchived: true},
		{name: "--archived false", args: []string{"project", "update", "--archived", "false", "BOOL"}, wantArchived: false},
		{name: "bare --archived before flag", args: []string{"project", "update", "--archived", "--name", "Bool Test", "BOOL"}, wantArchived: true},
		{name: "--archived 0", args: []string{"project", "update", "BOOL", "--archived", "0"}, wantArchived: false},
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

func TestIsLoopbackListenAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8080": true,
		"[::1]:8080":     true,
		"localhost:8080": true,
		":8080":          false,
		"0.0.0.0:8080":   false,
		"[::]:8080":      false,
		"192.168.1.5:80": false,
	} {
		if got := isLoopbackListenAddr(addr); got != want {
			t.Errorf("isLoopbackListenAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestStartIdempotencyPruner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "prune.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	now := time.Now().UnixMilli()
	pid, _ := store.NewUUIDv7()
	aid, _ := store.NewUUIDv7()
	if err := st.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID: pid, Kind: "human", Source: "local", ExternalID: "a",
			Handle: "a", DisplayName: "A", CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		a, err := q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID: aid, PrincipalID: p.ID, Handle: "a", DisplayName: "A", CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		if _, err := q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
			ActorID: a.ID, Key: "expired", Method: "POST", Path: "/api/v1/tasks",
			RequestHash: "h1", ResponseStatus: 201, ResponseBody: `{}`, CreatedAt: now - 10_000,
		}); err != nil {
			return err
		}
		_, err = q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
			ActorID: a.ID, Key: "fresh", Method: "POST", Path: "/api/v1/tasks",
			RequestHash: "h2", ResponseStatus: 201, ResponseBody: `{}`, CreatedAt: now,
		})
		return err
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	var wg sync.WaitGroup
	startIdempotencyPruner(ctx, &wg, st, 2*time.Second, 20*time.Millisecond)

	deadline := time.Now().Add(1 * time.Second)
	for {
		_, err := st.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
			ActorID: aid, Key: "expired",
		})
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for expired idempotency key to be pruned")
		}
		time.Sleep(15 * time.Millisecond)
	}

	if _, err := st.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
		ActorID: aid, Key: "fresh",
	}); err != nil {
		t.Fatalf("expected fresh key retained, got err=%v", err)
	}

	cancel()
	wg.Wait()
}

func TestBaseContextCancelsInFlightWaitOnShutdown(t *testing.T) {
	baseCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "wait-cancel.db")
	st, err := store.Open(baseCtx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(baseCtx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	brk := broker.New()
	svc := service.New(st, brk)
	api := httpapi.NewServer(st, svc, identity.Config{DefaultEmail: "alice@example.com", DefaultName: "Alice"})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	httpSrv := newHTTPServer(baseCtx, ln.Addr().String(), api)
	if httpSrv.WriteTimeout != 65*time.Second {
		t.Fatalf("WriteTimeout = %v, want 65s", httpSrv.WriteTimeout)
	}
	if httpSrv.ReadTimeout != 30*time.Second || httpSrv.ReadHeaderTimeout != 10*time.Second || httpSrv.IdleTimeout != 120*time.Second {
		t.Fatalf("unexpected timeouts: %+v", httpSrv)
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpSrv.Serve(ln)
	}()

	baseURL := "http://" + ln.Addr().String()
	createProjReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/projects", strings.NewReader(`{"key":"SD","name":"Shutdown"}`))
	createProjReq.Header.Set("Content-Type", "application/json")
	createProjReq.Header.Set("X-Actor-Email", "alice@example.com")
	createProjReq.Header.Set("X-Actor-Name", "Alice")
	resp, err := http.DefaultClient.Do(createProjReq)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	_ = resp.Body.Close()

	createTaskReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/tasks", strings.NewReader(`{"project_id":"SD","title":"Wait task"}`))
	createTaskReq.Header.Set("Content-Type", "application/json")
	createTaskReq.Header.Set("X-Actor-Email", "alice@example.com")
	createTaskReq.Header.Set("X-Actor-Name", "Alice")
	tResp, err := http.DefaultClient.Do(createTaskReq)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	var task struct {
		ReadableID  string `json:"readable_id"`
		LastEventID int64  `json:"last_event_id"`
	}
	_ = json.NewDecoder(tResp.Body).Decode(&task)
	_ = tResp.Body.Close()

	waitDone := make(chan int, 1)
	go func() {
		body, _ := json.Marshal(map[string]any{"after": task.LastEventID, "timeout_ms": 20000})
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/tasks/"+task.ReadableID+"/wait", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Actor-Email", "alice@example.com")
		req.Header.Set("X-Actor-Name", "Alice")
		r, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			waitDone <- -1
			return
		}
		_ = r.Body.Close()
		waitDone <- r.StatusCode
	}()

	time.Sleep(80 * time.Millisecond)

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown error: %v", err)
	}

	if gotErr := <-serveErr; !errors.Is(gotErr, http.ErrServerClosed) {
		t.Fatalf("Serve err = %v, want http.ErrServerClosed", gotErr)
	}
	<-waitDone
	_ = httptest.NewRecorder()
}

func TestCLIDisplayPolishHierarchyAndHandles(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "display.db")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--db", dbPath}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, _, errStr := exec("project", "create", "--key", "DSP", "--name", "Display"); code != 0 {
		t.Fatalf("project create: %d %s", code, errStr)
	}

	// 1. convene me has no kind= in text output.
	if code, out, errStr := exec("me"); code != 0 {
		t.Fatalf("me: %d %s", code, errStr)
	} else if !strings.Contains(out, "actor=alice (Alice)") || !strings.Contains(out, "email=alice@example.com") || strings.Contains(out, "kind=") {
		t.Fatalf("me text unexpected: %q", out)
	}

	// Create parent TASK-1, subtask TASK-2 (same status todo), subtask TASK-3 (in_progress).
	if code, _, errStr := exec("task", "create", "--project", "DSP", "--title", "Parent task", "--priority", "2"); code != 0 {
		t.Fatalf("create TASK-1: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "DSP", "--parent", "TASK-1", "--title", "Same col child", "--priority", "1"); code != 0 {
		t.Fatalf("create TASK-2: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "DSP", "--parent", "TASK-1", "--status", "in_progress", "--title", "Cross col child", "--priority", "3"); code != 0 {
		t.Fatalf("create TASK-3: %d %s", code, errStr)
	}
	if code, out, errStr := exec("task", "assign", "TASK-2", "--me"); code != 0 {
		t.Fatalf("assign TASK-2: %d %s", code, errStr)
	} else if !strings.Contains(out, "assignee=@alice") {
		t.Fatalf("expected assignee=@alice, got %q", out)
	}

	// 2. convene task list indents TASK-2 and TASK-3 under TASK-1 with └─ and shows @alice.
	if code, out, errStr := exec("task", "list", "--project", "DSP", "--sort", "number:asc"); code != 0 {
		t.Fatalf("task list: %d %s", code, errStr)
	} else {
		if !strings.Contains(out, "\n  └─ TASK-2\t") {
			t.Fatalf("expected TASK-2 indented under TASK-1 with '  └─ ', got:\n%s", out)
		}
		if !strings.Contains(out, "assignee=@alice") {
			t.Fatalf("expected assignee=@alice in task list, got:\n%s", out)
		}
	}

	// When filtering out parent (status=in_progress), TASK-3 shows (parent=TASK-1).
	if code, out, errStr := exec("task", "list", "--project", "DSP", "--status", "in_progress"); code != 0 {
		t.Fatalf("task list filtered: %d %s", code, errStr)
	} else if !strings.Contains(out, "(parent=TASK-1)") {
		t.Fatalf("expected (parent=TASK-1) when parent not in slice, got:\n%s", out)
	}

	// 3. convene board indents same-column subtask TASK-2 and tags cross-column TASK-3 with parent:TASK-1.
	if code, out, errStr := exec("board", "--project", "DSP"); code != 0 {
		t.Fatalf("board: %d %s", code, errStr)
	} else {
		if !strings.Contains(out, "    └─ TASK-2") {
			t.Fatalf("expected same-column indented '    └─ TASK-2' in board, got:\n%s", out)
		}
		if !strings.Contains(out, "[p3 parent:TASK-1]") {
			t.Fatalf("expected cross-column '[p3 parent:TASK-1]' in board, got:\n%s", out)
		}
	}

	// 4. convene task 2 shows parent=TASK-1.
	if code, out, errStr := exec("task", "2"); code != 0 {
		t.Fatalf("task 2: %d %s", code, errStr)
	} else if !strings.Contains(out, "parent=TASK-1") {
		t.Fatalf("expected parent=TASK-1 in task 2 output, got:\n%s", out)
	}

	// 5. convene task events shows actor=@alice instead of UUID.
	if code, out, errStr := exec("task", "events", "TASK-1"); code != 0 {
		t.Fatalf("task events: %d %s", code, errStr)
	} else if !strings.Contains(out, "actor=@alice") {
		t.Fatalf("expected actor=@alice in task events, got:\n%s", out)
	}
}

func TestCLIJSONUsageAndFlagErrors(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "json-err.db")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")

	cases := []struct {
		name     string
		args     []string
		wantCode string
	}{
		{name: "no command with --json", args: []string{"--json"}, wantCode: "usage_error"},
		{name: "unknown command with --json", args: []string{"nope", "--json"}, wantCode: "usage_error"},
		{name: "unknown global flag with --json", args: []string{"--bogus-global", "--json"}, wantCode: "flag_error"},
		{name: "unknown subcommand flag with trailing --json", args: []string{"--db", dbPath, "task", "list", "--bogus", "--json"}, wantCode: "flag_error"},
		{name: "unknown subcommand flag with --output=json", args: []string{"--db", dbPath, "task", "list", "--output=json", "--bogus"}, wantCode: "flag_error"},
		{name: "unknown subcommand flag with --output json", args: []string{"--db", dbPath, "task", "list", "--output", "json", "--bogus"}, wantCode: "flag_error"},
		{name: "invalid bool flag with --json", args: []string{"--db", dbPath, "task", "list", "--blocked", "bogus", "--json"}, wantCode: "flag_error"},
		{name: "missing required args task create", args: []string{"--db", dbPath, "--json", "task", "create", "--project", "APP"}, wantCode: "usage_error"},
		{name: "missing task ref on get", args: []string{"--db", dbPath, "task", "get", "--json"}, wantCode: "usage_error"},
		{name: "missing subcommand on project", args: []string{"--db", dbPath, "--json", "project"}, wantCode: "usage_error"},
		{name: "unknown task subcommand", args: []string{"--db", dbPath, "task", "not-a-cmd", "--json"}, wantCode: "usage_error"},
		{name: "invalid --output with --json", args: []string{"--db", dbPath, "task", "list", "--output", "xml", "--json"}, wantCode: "usage_error"},
		{name: "serve negative idempotency-ttl", args: []string{"--db", dbPath, "serve", "--idempotency-ttl", "-1s", "--json"}, wantCode: "usage_error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := run(tc.args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("args=%v code=%d, want 2 (stdout=%q stderr=%q)", tc.args, code, out.String(), errBuf.String())
			}
			var payload map[string]string
			if err := json.Unmarshal(errBuf.Bytes(), &payload); err != nil {
				t.Fatalf("args=%v stderr is not valid JSON: %v\nstderr=%q", tc.args, err, errBuf.String())
			}
			if payload["code"] != tc.wantCode || strings.TrimSpace(payload["error"]) == "" {
				t.Fatalf("args=%v payload=%+v, want code=%q and non-empty error", tc.args, payload, tc.wantCode)
			}
		})
	}
}

func TestCLIBulkCompleteExitCodeOnFailure(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bulk-exit.db")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--db", dbPath}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, _, errStr := exec("project", "create", "--key", "BLK", "--name", "Bulk"); code != 0 {
		t.Fatalf("project create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "BLK", "--title", "First"); code != 0 {
		t.Fatalf("task 1: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "BLK", "--title", "Second"); code != 0 {
		t.Fatalf("task 2: %d %s", code, errStr)
	}

	// Partial failure with explicit stale version -> outputs all results, exits 1 (text mode).
	code, out, errStr := exec("task", "bulk-complete", "TASK-1:v1", "TASK-2:v99")
	if code != 1 {
		t.Fatalf("bulk-complete stale version text mode code=%d, want 1 (out=%q err=%q)", code, out, errStr)
	}
	if !strings.Contains(out, "[0] ok TASK-1 -> done") || !strings.Contains(out, "[1] error (412 version_conflict)") {
		t.Fatalf("bulk-complete text output missing expected items:\n%s", out)
	}

	// Partial failure with missing ref (no :version) -> still records failed item in batch and exits 1 (JSON mode).
	code, out, errStr = exec("--json", "task", "bulk-complete", "TASK-2", "TASK-999")
	if code != 1 {
		t.Fatalf("bulk-complete missing ref json mode code=%d, want 1 (out=%q err=%q)", code, out, errStr)
	}
	var res service.BulkTaskResponse
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("bulk-complete json invalid: %v\n%s", err, out)
	}
	if len(res.Results) != 2 || !res.Results[0].OK || res.Results[1].OK || res.Results[1].Status != http.StatusNotFound {
		t.Fatalf("bulk-complete results unexpected: %+v", res.Results)
	}

	// All succeeding -> exit 0.
	if code, _, errStr := exec("task", "reopen", "TASK-1"); code != 0 {
		t.Fatalf("reopen TASK-1: %d %s", code, errStr)
	}
	code, out, errStr = exec("task", "bulk-complete", "TASK-1")
	if code != 0 || !strings.Contains(out, "ok TASK-1 -> done") {
		t.Fatalf("bulk-complete all-ok code=%d out=%q err=%q", code, out, errStr)
	}
}

func TestCLIBoardIncludeDeferredAndQueryValidationSearch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "board-query.db")
	t.Setenv("GIT_AUTHOR_EMAIL", "alice@example.com")
	t.Setenv("GIT_AUTHOR_NAME", "Alice")

	exec := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		full := append([]string{"--db", dbPath}, args...)
		code := run(full, &out, &errBuf)
		return code, out.String(), errBuf.String()
	}

	if code, _, errStr := exec("project", "create", "--key", "BRD", "--name", "Board"); code != 0 {
		t.Fatalf("project create: %d %s", code, errStr)
	}
	if code, _, errStr := exec("task", "create", "--project", "BRD", "--title", "Active task"); code != 0 {
		t.Fatalf("task 1: %d %s", code, errStr)
	}
	futureStart := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	if code, _, errStr := exec("task", "create", "--project", "BRD", "--title", "Future task", "--start-at", futureStart); code != 0 {
		t.Fatalf("task 2: %d %s", code, errStr)
	}

	// Default board hides deferred task.
	code, out, errStr := exec("board", "--project", "BRD")
	if code != 0 {
		t.Fatalf("board: %d %s", code, errStr)
	}
	if strings.Contains(out, "Future task") || strings.Contains(out, "DEFERRED") {
		t.Fatalf("default board should hide deferred task:\n%s", out)
	}

	// board --include-deferred shows deferred task with DEFERRED tag.
	code, out, errStr = exec("board", "--project", "BRD", "--include-deferred")
	if code != 0 {
		t.Fatalf("board --include-deferred: %d %s", code, errStr)
	}
	if !strings.Contains(out, "Future task") || !strings.Contains(out, "DEFERRED") {
		t.Fatalf("board --include-deferred should show DEFERRED tag:\n%s", out)
	}

	// Query validation: negative --limit and out-of-range --priority fail with validation_error.
	for _, args := range [][]string{
		{"--json", "task", "list", "--project", "BRD", "--limit", "-5"},
		{"--json", "task", "list", "--project", "BRD", "--priority", "9"},
	} {
		code, _, errStr := exec(args...)
		if code != 1 {
			t.Fatalf("%v code=%d, want 1 (err=%q)", args, code, errStr)
		}
		var errObj map[string]any
		if err := json.Unmarshal([]byte(errStr), &errObj); err != nil || errObj["code"] != "validation_error" {
			t.Fatalf("%v stderr=%q, want validation_error", args, errStr)
		}
	}

	// --q TASK-1 and --q #1 find TASK-1 even though its title doesn't mention TASK-1.
	for _, q := range []string{"TASK-1", "task-1", "#1"} {
		code, out, errStr := exec("--json", "task", "list", "--project", "BRD", "--q", q)
		if code != 0 {
			t.Fatalf("task list --q %s: %d %s", q, code, errStr)
		}
		var res service.TaskQueryResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(res.Tasks) != 1 || res.Tasks[0].ReadableID != "TASK-1" {
			t.Fatalf("task list --q %s got %+v, want [TASK-1]", q, res.Tasks)
		}
	}
}
