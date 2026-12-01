package e2e_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/client"
)

type cliRunner struct {
	t       *testing.T
	baseURL string
	login   string
	name    string
	profile string
}

func (r *cliRunner) run(args ...string) (int, string, string) {
	r.t.Helper()
	full := []string{
		"--url", r.baseURL,
		"--tailscale-login", r.login,
		"--tailscale-name", r.name,
	}
	if r.profile != "" {
		full = append(full, "--profile", r.profile)
	}
	full = append(full, args...)

	cmd := exec.Command(conveneBin, full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			r.t.Fatalf("exec convene %v failed: %v", full, err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func (r *cliRunner) mustOK(args ...string) (string, string) {
	r.t.Helper()
	code, out, errStr := r.run(args...)
	if code != 0 {
		r.t.Fatalf("convene %v exited %d (want 0)\nstdout:\n%s\nstderr:\n%s", args, code, out, errStr)
	}
	return out, errStr
}

func (r *cliRunner) mustJSON(dst any, args ...string) string {
	r.t.Helper()
	full := append([]string{"--output", "json"}, args...)
	out, errStr := r.mustOK(full...)
	if !json.Valid([]byte(out)) {
		r.t.Fatalf("convene %v stdout is not valid JSON:\n%s", full, out)
	}
	if dst != nil {
		if err := json.Unmarshal([]byte(out), dst); err != nil {
			r.t.Fatalf("unmarshal stdout from %v: %v\nstdout:\n%s", full, err, out)
		}
	}
	return errStr
}

func TestCLI_FullLifecycleRealBinary(t *testing.T) {
	srv := startServer(t)

	human := &cliRunner{
		t:       t,
		baseURL: srv.URL,
		login:   "ada@example.com",
		name:    "Ada Lovelace",
	}
	agent := &cliRunner{
		t:       t,
		baseURL: srv.URL,
		login:   "ada@example.com",
		name:    "Ada Lovelace",
		profile: "claude",
	}

	// 1. health, me, actors (both text and json)
	out, _ := human.mustOK("health")
	if strings.TrimSpace(out) != "ok" {
		t.Fatalf("health text = %q, want ok", out)
	}
	var healthJSON client.HealthResponse
	human.mustJSON(&healthJSON, "health")
	if healthJSON.Status != "ok" {
		t.Fatalf("health json = %+v", healthJSON)
	}

	out, _ = agent.mustOK("me")
	if !strings.Contains(out, "ada/claude") || !strings.Contains(out, "profile=claude") {
		t.Fatalf("me text unexpected: %q", out)
	}
	var meAgent client.MeResponse
	errStr := agent.mustJSON(&meAgent, "--request", "me")
	if !strings.Contains(errStr, "> GET "+srv.URL+"/api/v1/me") {
		t.Fatalf("expected --request GET /api/v1/me on stderr, got:\n%s", errStr)
	}

	var meHuman client.MeResponse
	human.mustJSON(&meHuman, "me")

	out, _ = human.mustOK("actors")
	if !strings.Contains(out, "ada/claude") {
		t.Fatalf("actors text missing ada/claude: %q", out)
	}
	var actorsJSON struct {
		Actors []client.Actor `json:"actors"`
	}
	human.mustJSON(&actorsJSON, "actors")
	if len(actorsJSON.Actors) != 2 {
		t.Fatalf("expected 2 actors, got %d", len(actorsJSON.Actors))
	}

	// 2. project create, list, get, update --archived true/false (v1.2 bool fix), delete
	var proj client.Project
	errStr = human.mustJSON(&proj, "--request", "project", "create", "--key", "CLI", "--name", "CLI Project", "--description", "initial")
	if !strings.Contains(errStr, "> POST "+srv.URL+"/api/v1/projects") || !strings.Contains(errStr, `"key": "CLI"`) {
		t.Fatalf("expected --request POST + JSON body on stderr, got:\n%s", errStr)
	}

	out, _ = human.mustOK("project", "list")
	if !strings.Contains(out, "CLI\t") {
		t.Fatalf("project list text unexpected: %q", out)
	}
	out, _ = human.mustOK("project", "get", "CLI")
	if !strings.Contains(out, "CLI Project") {
		t.Fatalf("project get text unexpected: %q", out)
	}

	// Archive with --archived true
	var archivedProj client.Project
	human.mustJSON(&archivedProj, "project", "update", "CLI", "--archived", "true")
	if archivedProj.ArchivedAt == nil {
		t.Fatalf("expected archived_at set after --archived true")
	}

	// Default project list excludes archived; --include-archived includes
	var projList struct {
		Projects []client.Project `json:"projects"`
	}
	human.mustJSON(&projList, "project", "list")
	if len(projList.Projects) != 0 {
		t.Fatalf("expected 0 projects in default list when archived, got %+v", projList.Projects)
	}
	human.mustJSON(&projList, "project", "list", "--include-archived")
	if len(projList.Projects) != 1 {
		t.Fatalf("expected 1 project with --include-archived, got %+v", projList.Projects)
	}

	// Unarchive with --archived false (verifying v1.2 bool fix!)
	var unarchivedProj client.Project
	human.mustJSON(&unarchivedProj, "project", "update", "CLI", "--archived", "false")
	if unarchivedProj.ArchivedAt != nil {
		t.Fatalf("expected archived_at nil after --archived false, got %v", *unarchivedProj.ArchivedAt)
	}

	// Create disposable project and test project delete
	human.mustOK("project", "create", "--key", "TEMP", "--name", "Temp")
	out, _ = human.mustOK("project", "delete", "TEMP")
	if !strings.Contains(out, "deleted project TEMP") {
		t.Fatalf("project delete output = %q", out)
	}

	// 3. label create, list, update, delete
	var lblBug client.Label
	human.mustJSON(&lblBug, "label", "create", "--name", "bug", "--color", "#ff0000")
	human.mustOK("label", "create", "--name", "tmp-lbl", "--color", "#00ff00")

	out, _ = human.mustOK("label", "list")
	if !strings.Contains(out, "bug") || !strings.Contains(out, "tmp-lbl") {
		t.Fatalf("label list text unexpected: %q", out)
	}
	var updatedLbl client.Label
	human.mustJSON(&updatedLbl, "label", "update", "tmp-lbl", "--name", "urgent", "--color", "#ffaa00")
	if updatedLbl.Name != "urgent" || updatedLbl.Color == nil || *updatedLbl.Color != "#ffaa00" {
		t.Fatalf("label update mismatch: %+v", updatedLbl)
	}
	human.mustOK("label", "create", "--name", "dropme")
	out, _ = human.mustOK("label", "delete", "dropme")
	if !strings.Contains(out, "deleted label dropme") {
		t.Fatalf("label delete output = %q", out)
	}

	// 4. task create (--parent, --start-at, --due-at), task get, task query, patch, assign, unassign, move, complete, reopen, delete, restore
	now := time.Now().UTC()
	pastStart := now.Add(-1 * time.Hour).Format(time.RFC3339)
	futureStart := now.Add(24 * time.Hour).Format(time.RFC3339)
	futureDue := now.Add(48 * time.Hour).Format(time.RFC3339)

	var t1 client.Task
	errStr = agent.mustJSON(&t1, "--request", "task", "create",
		"--project", "CLI",
		"--title", "Parent task",
		"--description", "Main root task",
		"--priority", "2",
		"--start-at", pastStart,
		"--due-at", futureDue,
		"--label", "bug",
	)
	if !strings.Contains(errStr, "> POST "+srv.URL+"/api/v1/tasks") || !strings.Contains(errStr, `"title": "Parent task"`) {
		t.Fatalf("expected --request POST task body on stderr, got:\n%s", errStr)
	}
	if t1.ReadableID != "TASK-1" {
		t.Fatalf("expected TASK-1, got %s", t1.ReadableID)
	}

	var t2 client.Task
	human.mustJSON(&t2, "task", "create",
		"--project", "CLI",
		"--parent", "TASK-1",
		"--title", "Child blocker",
	)
	if t2.ParentTaskID == nil || *t2.ParentTaskID != t1.ID {
		t.Fatalf("expected child parent_task_id=%s, got %v", t1.ID, t2.ParentTaskID)
	}

	var t3Deferred client.Task
	human.mustJSON(&t3Deferred, "task", "create",
		"--project", "CLI",
		"--title", "Deferred future task",
		"--start-at", futureStart,
		"--due-at", futureDue,
	)

	// task label-add / label-rm
	out, _ = human.mustOK("task", "label-add", "TASK-1", "urgent")
	if !strings.Contains(out, "urgent") {
		t.Fatalf("label-add output = %q", out)
	}
	out, _ = human.mustOK("task", "label-rm", "TASK-1", "urgent")
	if !strings.Contains(out, "removed label urgent") {
		t.Fatalf("label-rm output = %q", out)
	}

	// task dep-add / dep-rm
	out, _ = human.mustOK("task", "dep-add", "TASK-1", "TASK-2")
	if !strings.Contains(out, "TASK-1 depends on 1 task(s)") {
		t.Fatalf("dep-add output = %q", out)
	}

	// task query flags: --blocked true, --blocked false, --ready, --tz, --include-deferred, --include
	var qres client.TaskQueryResult
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--blocked", "true", "--include", "labels,dependencies,subtasks")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t1.ID {
		t.Fatalf("query --blocked true got %+v, want TASK-1", qres.Tasks)
	}
	if len(qres.Tasks[0].Subtasks) != 1 || len(qres.Tasks[0].Dependencies) != 1 || len(qres.Tasks[0].Labels) != 1 {
		t.Fatalf("expected subtasks/deps/labels included on TASK-1: %+v", qres.Tasks[0])
	}

	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--blocked", "false", "--tz", "Asia/Shanghai")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t2.ID {
		t.Fatalf("query --blocked false got %+v, want TASK-2", qres.Tasks)
	}

	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--ready")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t2.ID {
		t.Fatalf("query --ready got %+v, want TASK-2", qres.Tasks)
	}

	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--include-deferred")
	if len(qres.Tasks) != 3 {
		t.Fatalf("query --include-deferred len = %d, want 3", len(qres.Tasks))
	}

	// Remove dependency TASK-1 -> TASK-2
	out, _ = human.mustOK("task", "dep-rm", "TASK-1", "TASK-2")
	if !strings.Contains(out, "removed dependency TASK-1 -> TASK-2") {
		t.Fatalf("dep-rm output = %q", out)
	}

	// task get (text & json)
	out, _ = human.mustOK("task", "get", "TASK-1", "--include", "labels,subtasks")
	if !strings.Contains(out, "TASK-1") || !strings.Contains(out, "labels: bug") || !strings.Contains(out, "subtasks: TASK-2") {
		t.Fatalf("task get text unexpected:\n%s", out)
	}

	// task patch, assign, unassign, move, complete, reopen
	out, _ = human.mustOK("task", "patch", "TASK-1", "--title", "Parent task edited")
	if !strings.Contains(out, "Parent task edited") {
		t.Fatalf("task patch output = %q", out)
	}
	out, _ = human.mustOK("task", "assign", "TASK-1", "--assignee", meHuman.Actor.ID)
	if !strings.Contains(out, meHuman.Actor.ID) {
		t.Fatalf("task assign output = %q", out)
	}
	out, _ = human.mustOK("task", "unassign", "TASK-1")
	if !strings.Contains(out, "assignee=-") {
		t.Fatalf("task unassign output = %q", out)
	}
	out, _ = human.mustOK("task", "move", "TASK-1", "--status", "in_progress")
	if !strings.Contains(out, "[in_progress]") {
		t.Fatalf("task move output = %q", out)
	}
	out, _ = human.mustOK("task", "complete", "TASK-1")
	if !strings.Contains(out, "[done]") {
		t.Fatalf("task complete output = %q", out)
	}

	// --include-closed query sees completed TASK-1
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--include-closed")
	foundDone := false
	for _, tk := range qres.Tasks {
		if tk.ID == t1.ID && tk.Status == "done" {
			foundDone = true
		}
	}
	if !foundDone {
		t.Fatalf("expected TASK-1 in --include-closed query")
	}

	out, _ = human.mustOK("task", "reopen", "TASK-1")
	if !strings.Contains(out, "[todo]") {
		t.Fatalf("task reopen output = %q", out)
	}

	// task delete & --include-deleted & restore
	out, _ = human.mustOK("task", "delete", t3Deferred.ReadableID)
	if !strings.Contains(out, "deleted "+t3Deferred.ReadableID) {
		t.Fatalf("task delete output = %q", out)
	}
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--include-deleted", "--include-deferred")
	foundDel := false
	for _, tk := range qres.Tasks {
		if tk.ID == t3Deferred.ID && tk.DeletedAt != nil {
			foundDel = true
		}
	}
	if !foundDel {
		t.Fatalf("expected deleted %s in --include-deleted query", t3Deferred.ReadableID)
	}
	var restored client.Task
	human.mustJSON(&restored, "task", "restore", t3Deferred.ReadableID)
	if restored.DeletedAt != nil {
		t.Fatalf("expected restored deleted_at=nil")
	}

	// 5. task comment, comment-edit, comment-delete, events
	var cmtEv client.Event
	agent.mustJSON(&cmtEv, "task", "comment", "TASK-1", "--body", "Agent comment")
	if cmtEv.Type != "comment.created" {
		t.Fatalf("comment event unexpected: %+v", cmtEv)
	}
	var editedEv client.Event
	agent.mustJSON(&editedEv, "task", "comment-edit", "TASK-1", "--event-id", strconv.FormatInt(cmtEv.ID, 10), "--body", "Agent comment edited")
	if editedEv.EditedAt == nil {
		t.Fatalf("expected edited_at set: %+v", editedEv)
	}
	out, _ = agent.mustOK("task", "comment-delete", "TASK-1", "--event-id", strconv.FormatInt(cmtEv.ID, 10))
	if !strings.Contains(out, fmt.Sprintf("deleted comment %d on TASK-1", cmtEv.ID)) {
		t.Fatalf("comment-delete output = %q", out)
	}

	var evList struct {
		Events []client.Event `json:"events"`
	}
	human.mustJSON(&evList, "task", "events", "TASK-1", "--after", "0")
	if len(evList.Events) == 0 {
		t.Fatalf("expected non-empty events for TASK-1")
	}
	lastEventID := evList.Events[len(evList.Events)-1].ID

	// 6. task wait: exit 0 on event, exit 2 on timeout, exit 1 on server error/disconnect
	code, out, errStr := human.run("task", "wait", "TASK-1", "--after", "0", "--timeout-ms", "0")
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("wait hit: code=%d out=%q err=%q, want code=0", code, out, errStr)
	}

	code, out, errStr = human.run("task", "wait", "TASK-1", "--after", strconv.FormatInt(lastEventID, 10), "--timeout-ms", "0")
	if code != 2 || strings.TrimSpace(out) != "timeout" {
		t.Fatalf("wait timeout: code=%d out=%q err=%q, want code=2 out=timeout", code, out, errStr)
	}

	// Concurrent live blocking `convene task wait --timeout-ms 5000` woken by `convene task comment` -> exit 0
	type waitProcRes struct {
		code   int
		out    string
		errStr string
	}
	waitCh := make(chan waitProcRes, 1)
	go func() {
		c, o, e := human.run("task", "wait", "TASK-1", "--after", strconv.FormatInt(lastEventID, 10), "--timeout-ms", "5000")
		waitCh <- waitProcRes{code: c, out: o, errStr: e}
	}()
	time.Sleep(150 * time.Millisecond)
	agent.mustOK("task", "comment", "TASK-1", "--body", "Wake up CLI wait")
	select {
	case wres := <-waitCh:
		if wres.code != 0 || !strings.Contains(wres.out, "Wake up CLI wait") {
			t.Fatalf("blocking wait wakeup failed: code=%d out=%q err=%q", wres.code, wres.out, wres.errStr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for blocking `convene task wait` to wake up")
	}

	// Additional CLI flags: --clear-parent, --clear-due, --clear-start, --clear-color, --assignee-me, --unassigned, --q
	human.mustOK("task", "assign", "TASK-2", "--me")
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--assignee-me")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t2.ID {
		t.Fatalf("query --assignee-me got %+v, want TASK-2", qres.Tasks)
	}
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--unassigned")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t1.ID {
		t.Fatalf("query --unassigned got %+v, want TASK-1", qres.Tasks)
	}
	human.mustJSON(&qres, "task", "query", "--project", "CLI", "--q", "Parent")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ID != t1.ID {
		t.Fatalf("query --q Parent got %+v, want TASK-1", qres.Tasks)
	}

	var clearedT2 client.Task
	human.mustJSON(&clearedT2, "task", "patch", "TASK-2", "--clear-parent")
	if clearedT2.ParentTaskID != nil {
		t.Fatalf("expected parent_task_id nil after --clear-parent, got %v", *clearedT2.ParentTaskID)
	}
	var clearedT1 client.Task
	human.mustJSON(&clearedT1, "task", "patch", "TASK-1", "--clear-due", "--clear-start")
	if clearedT1.DueAt != nil || clearedT1.StartAt != nil {
		t.Fatalf("expected due_at/start_at nil after --clear-due/--clear-start, got due=%v start=%v", clearedT1.DueAt, clearedT1.StartAt)
	}
	var clearedLbl client.Label
	human.mustJSON(&clearedLbl, "label", "update", "bug", "--clear-color")
	if clearedLbl.Color != nil {
		t.Fatalf("expected label color nil after --clear-color, got %v", *clearedLbl.Color)
	}

	// 7. task bulk-complete
	out, _ = human.mustOK("task", "bulk-complete", "TASK-1", "TASK-2")
	if !strings.Contains(out, "ok TASK-1 -> done") || !strings.Contains(out, "ok TASK-2 -> done") {
		t.Fatalf("bulk-complete output unexpected:\n%s", out)
	}

	// 8. ref upsert, lookup, list, delete
	out, _ = human.mustOK("ref", "upsert", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "github", "--external-id", "org/repo#99", "--external-url", "https://github.com/org/repo/issues/99")
	if !strings.Contains(out, "github:org/repo#99 -> task") {
		t.Fatalf("ref upsert output = %q", out)
	}
	out, _ = human.mustOK("ref", "lookup", "--provider", "github", "--external-id", "org/repo#99")
	if !strings.Contains(out, "github:org/repo#99") {
		t.Fatalf("ref lookup output = %q", out)
	}
	var refsOut struct {
		ExternalRefs []client.ExternalRef `json:"external_refs"`
	}
	human.mustJSON(&refsOut, "ref", "list", "--entity-type", "task", "--entity-id", "TASK-1")
	if len(refsOut.ExternalRefs) != 1 {
		t.Fatalf("ref list len=%d, want 1", len(refsOut.ExternalRefs))
	}
	out, _ = human.mustOK("ref", "delete", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "github", "--external-id", "org/repo#99")
	if !strings.Contains(out, "deleted ref github:org/repo#99") {
		t.Fatalf("ref delete output = %q", out)
	}

	// 9. task wait exit code 1 on server error/disconnect (e.g. non-existent task OR server stopped)
	code, _, _ = human.run("task", "wait", "TASK-99999", "--after", "0", "--timeout-ms", "0")
	if code != 1 {
		t.Fatalf("wait on missing task exit code = %d, want 1", code)
	}

	if err := srv.Stop(syscall.SIGTERM); err != nil {
		t.Fatalf("stop server: %v", err)
	}
	code, _, _ = human.run("task", "wait", "TASK-1", "--after", "0", "--timeout-ms", "100")
	if code != 1 {
		t.Fatalf("wait against stopped server exit code = %d, want 1", code)
	}
}
