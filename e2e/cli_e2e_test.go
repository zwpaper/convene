package e2e_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

type cliRunner struct {
	t              *testing.T
	cwd            string
	gitAuthorEmail string
	gitAuthorName  string
}

func (r *cliRunner) run(args ...string) (int, string, string) {
	r.t.Helper()
	full := []string{"--cwd", r.cwd}
	full = append(full, args...)

	cmd := exec.Command(conveneBin, full...)
	env := os.Environ()
	if r.gitAuthorEmail != "" || r.gitAuthorName != "" {
		env = append(env,
			"GIT_AUTHOR_EMAIL="+r.gitAuthorEmail,
			"GIT_AUTHOR_NAME="+r.gitAuthorName,
			"GIT_COMMITTER_EMAIL=",
			"GIT_COMMITTER_NAME=",
		)
	}
	cmd.Env = env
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
	full := append([]string{"--json"}, args...)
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

func TestCLI_DirectSQLiteFullLifecycleRealBinary(t *testing.T) {
	workDir := t.TempDir()

	human := &cliRunner{
		t:              t,
		cwd:            workDir,
		gitAuthorEmail: "ada@example.com",
		gitAuthorName:  "Ada Lovelace",
	}
	claude := &cliRunner{
		t:              t,
		cwd:            workDir,
		gitAuthorEmail: "claude@agent.local",
		gitAuthorName:  "Claude",
	}

	// 1. init (creates .convene/convene.db directly on disk, no daemon running)
	out, _ := human.mustOK("init", "--project", "CLI", "--name", "CLI Project")
	wantDB := filepath.Join(workDir, ".convene", "convene.db")
	if strings.TrimSpace(out) != wantDB {
		t.Fatalf("init output = %q, want %q", strings.TrimSpace(out), wantDB)
	}

	// Verify discovery works from a nested subdirectory.
	subDir := filepath.Join(workDir, "src", "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subRunner := &cliRunner{
		t:              t,
		cwd:            subDir,
		gitAuthorEmail: "ada@example.com",
		gitAuthorName:  "Ada Lovelace",
	}
	var meSub MeResponse
	subRunner.mustJSON(&meSub, "me")
	if meSub.Principal.Source != "local" || meSub.Principal.ExternalID != "ada@example.com" || meSub.Actor.Handle != "ada" {
		t.Fatalf("me from subdir unexpected: %+v", meSub)
	}

	// 2. me, actors (1D user identity switched via GIT_AUTHOR_NAME + GIT_AUTHOR_EMAIL)
	out, _ = claude.mustOK("me")
	if !strings.Contains(out, "actor=claude") || strings.Contains(out, "kind=") {
		t.Fatalf("me text unexpected (expected no kind=): %q", out)
	}
	var meClaude, meHuman MeResponse
	claude.mustJSON(&meClaude, "me")
	human.mustJSON(&meHuman, "me")
	if meClaude.Principal.ID == meHuman.Principal.ID || meClaude.Actor.ID == meHuman.Actor.ID {
		t.Fatalf("expected distinct principal and actor IDs for 1D identity: human=%+v claude=%+v", meHuman, meClaude)
	}
	if meClaude.Principal.Kind != "human" || meClaude.Actor.Handle != "claude" || meClaude.Actor.DisplayName != "Claude" || meClaude.Actor.Profile != nil {
		t.Fatalf("unexpected 1D claude me response: %+v", meClaude)
	}

	out, _ = human.mustOK("actors")
	if !strings.Contains(out, "\tclaude\t") {
		t.Fatalf("actors text missing claude: %q", out)
	}
	var actorsJSON struct {
		Actors []Actor `json:"actors"`
	}
	human.mustJSON(&actorsJSON, "actors")
	if len(actorsJSON.Actors) != 2 {
		t.Fatalf("expected 2 actors, got %d", len(actorsJSON.Actors))
	}

	// 3. project list, get, update --archived true/false, create/delete
	out, _ = human.mustOK("project", "list")
	if !strings.Contains(out, "CLI\t") {
		t.Fatalf("project list text unexpected: %q", out)
	}
	out, _ = human.mustOK("project", "get", "CLI")
	if !strings.Contains(out, "CLI Project") {
		t.Fatalf("project get text unexpected: %q", out)
	}

	var archivedProj Project
	human.mustJSON(&archivedProj, "project", "update", "CLI", "--archived", "true")
	if archivedProj.ArchivedAt == nil {
		t.Fatalf("expected archived_at set after --archived true")
	}

	var projList struct {
		Projects []Project `json:"projects"`
	}
	human.mustJSON(&projList, "project", "list")
	if len(projList.Projects) != 0 {
		t.Fatalf("expected 0 projects in default list when archived, got %+v", projList.Projects)
	}
	human.mustJSON(&projList, "project", "list", "--include-archived")
	if len(projList.Projects) != 1 {
		t.Fatalf("expected 1 project with --include-archived, got %+v", projList.Projects)
	}

	var unarchivedProj Project
	human.mustJSON(&unarchivedProj, "project", "update", "CLI", "--archived", "false")
	if unarchivedProj.ArchivedAt != nil {
		t.Fatalf("expected archived_at nil after --archived false, got %v", *unarchivedProj.ArchivedAt)
	}

	human.mustOK("project", "create", "--key", "TEMP", "--name", "Temp")
	out, _ = human.mustOK("project", "delete", "TEMP")
	if !strings.Contains(out, "deleted project TEMP") {
		t.Fatalf("project delete output = %q", out)
	}

	// 4. label create, list, update, delete
	var lblBug Label
	human.mustJSON(&lblBug, "label", "create", "--name", "bug", "--color", "#ff0000")
	human.mustOK("label", "create", "--name", "tmp-lbl", "--color", "#00ff00")

	out, _ = human.mustOK("label", "list")
	if !strings.Contains(out, "bug") || !strings.Contains(out, "tmp-lbl") {
		t.Fatalf("label list text unexpected: %q", out)
	}
	var updatedLbl Label
	human.mustJSON(&updatedLbl, "label", "update", "tmp-lbl", "--name", "urgent", "--color", "#ffaa00")
	if updatedLbl.Name != "urgent" || updatedLbl.Color == nil || *updatedLbl.Color != "#ffaa00" {
		t.Fatalf("label update mismatch: %+v", updatedLbl)
	}
	human.mustOK("label", "create", "--name", "dropme")
	out, _ = human.mustOK("label", "delete", "dropme")
	if !strings.Contains(out, "deleted label dropme") {
		t.Fatalf("label delete output = %q", out)
	}

	// 5. task create, `convene task 1` shorthand, edit/patch, query (--blocked false), board
	now := time.Now().UTC()
	pastStart := now.Add(-1 * time.Hour).Format(time.RFC3339)
	futureStart := now.Add(24 * time.Hour).Format(time.RFC3339)
	futureDue := now.Add(48 * time.Hour).Format(time.RFC3339)

	var t1 Task
	claude.mustJSON(&t1, "task", "create",
		"--project", "CLI",
		"--title", "Parent task",
		"--description", "Main root task",
		"--priority", "2",
		"--start-at", pastStart,
		"--due-at", futureDue,
		"--label", "bug",
	)
	if t1.ReadableID != "TASK-1" || t1.CreatedBy != meClaude.Actor.ID {
		t.Fatalf("unexpected TASK-1: %+v", t1)
	}

	// Shorthand `convene task 1`
	out, _ = human.mustOK("task", "1", "--include", "labels")
	if !strings.Contains(out, "TASK-1") || !strings.Contains(out, "Parent task") || !strings.Contains(out, "labels: bug") {
		t.Fatalf("`convene task 1` shorthand output unexpected:\n%s", out)
	}

	var t2 Task
	human.mustJSON(&t2, "task", "create",
		"--project", "CLI",
		"--parent", "1",
		"--title", "Child blocker",
	)
	if t2.ParentTaskID == nil || *t2.ParentTaskID != t1.ID {
		t.Fatalf("expected child parent_task_id=%s, got %v", t1.ID, t2.ParentTaskID)
	}
	if t2.ParentReadableID == nil || *t2.ParentReadableID != "TASK-1" {
		t.Fatalf("expected child parent_readable_id=TASK-1, got %v", t2.ParentReadableID)
	}

	// Shorthand `convene task 2` shows parent=TASK-1
	out, _ = human.mustOK("task", "2")
	if !strings.Contains(out, "parent=TASK-1") {
		t.Fatalf("`convene task 2` expected parent=TASK-1, got:\n%s", out)
	}

	// `convene task list` indents TASK-2 under TASK-1 with └─
	out, _ = human.mustOK("task", "list", "--project", "CLI", "--sort", "number:asc")
	if !strings.Contains(out, "\n  └─ TASK-2\t") {
		t.Fatalf("`convene task list` expected TASK-2 indented under TASK-1, got:\n%s", out)
	}

	var t3Deferred Task
	human.mustJSON(&t3Deferred, "task", "create",
		"--project", "CLI",
		"--title", "Deferred future task",
		"--start-at", futureStart,
		"--due-at", futureDue,
	)

	// label-add / label-rm
	out, _ = human.mustOK("task", "label-add", "TASK-1", "urgent")
	if !strings.Contains(out, "urgent") {
		t.Fatalf("label-add output = %q", out)
	}
	out, _ = human.mustOK("task", "label-rm", "TASK-1", "urgent")
	if !strings.Contains(out, "removed label urgent") {
		t.Fatalf("label-rm output = %q", out)
	}

	// dep-add / query --blocked false / --ready / --include-deferred / dep-rm
	out, _ = human.mustOK("task", "dep-add", "TASK-1", "TASK-2")
	if !strings.Contains(out, "TASK-1 depends on 1 task(s)") {
		t.Fatalf("dep-add output = %q", out)
	}

	var qres TaskQueryResult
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

	human.mustJSON(&qres, "task", "list", "--project", "CLI", "--include-deferred")
	if len(qres.Tasks) != 3 {
		t.Fatalf("task list --include-deferred len = %d, want 3", len(qres.Tasks))
	}

	out, _ = human.mustOK("task", "dep-rm", "TASK-1", "TASK-2")
	if !strings.Contains(out, "removed dependency TASK-1 -> TASK-2") {
		t.Fatalf("dep-rm output = %q", out)
	}

	// task edit (alias for patch), assign, unassign, move, complete, reopen
	out, _ = human.mustOK("task", "edit", "1", "--title", "Parent task edited")
	if !strings.Contains(out, "Parent task edited") {
		t.Fatalf("task edit output = %q", out)
	}
	out, _ = human.mustOK("task", "assign", "TASK-1", "--assignee", meHuman.Actor.ID)
	if !strings.Contains(out, "assignee=@"+meHuman.Actor.Handle) {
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

	// board command shows grouped Kanban columns (cross-column subtask tagged with parent:TASK-1)
	out, _ = human.mustOK("board", "--project", "CLI")
	if !strings.Contains(out, "== Backlog") ||
		!strings.Contains(out, "== Todo (1) ==") ||
		!strings.Contains(out, "== In Progress (1) ==") ||
		!strings.Contains(out, "== Done (0) ==") ||
		!strings.Contains(out, "Parent task edited") ||
		!strings.Contains(out, "parent:TASK-1") {
		t.Fatalf("board output unexpected:\n%s", out)
	}

	// Move TASK-1 back to todo briefly to verify same-column subtask indentation on board
	human.mustOK("task", "move", "TASK-1", "--status", "todo")
	out, _ = human.mustOK("board", "--project", "CLI")
	if !strings.Contains(out, "    └─ TASK-2") {
		t.Fatalf("board expected same-column subtask indented '    └─ TASK-2', got:\n%s", out)
	}
	human.mustOK("task", "move", "TASK-1", "--status", "in_progress")

	out, _ = human.mustOK("task", "complete", "TASK-1")
	if !strings.Contains(out, "[done]") {
		t.Fatalf("task complete output = %q", out)
	}
	out, _ = human.mustOK("board", "--project", "CLI", "--include-closed")
	if !strings.Contains(out, "== Done (1) ==") {
		t.Fatalf("board --include-closed output unexpected:\n%s", out)
	}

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

	// delete & --include-deleted & restore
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
	var restored Task
	human.mustJSON(&restored, "task", "restore", t3Deferred.ReadableID)
	if restored.DeletedAt != nil {
		t.Fatalf("expected restored deleted_at=nil")
	}

	// 6. task comment, comment-edit, comment-delete, events, wait
	var cmtEv Event
	claude.mustJSON(&cmtEv, "task", "comment", "TASK-1", "--body", "Claude comment")
	if cmtEv.Type != "comment.created" {
		t.Fatalf("comment event unexpected: %+v", cmtEv)
	}
	var editedEv Event
	claude.mustJSON(&editedEv, "task", "comment-edit", "TASK-1", "--event-id", strconv.FormatInt(cmtEv.ID, 10), "--body", "Claude comment edited")
	if editedEv.EditedAt == nil {
		t.Fatalf("expected edited_at set: %+v", editedEv)
	}
	out, _ = claude.mustOK("task", "comment-delete", "TASK-1", "--event-id", strconv.FormatInt(cmtEv.ID, 10))
	if !strings.Contains(out, fmt.Sprintf("deleted comment %d on TASK-1", cmtEv.ID)) {
		t.Fatalf("comment-delete output = %q", out)
	}

	var evList struct {
		Events []Event `json:"events"`
	}
	human.mustJSON(&evList, "task", "events", "TASK-1", "--after", "0")
	if len(evList.Events) == 0 {
		t.Fatalf("expected non-empty events for TASK-1")
	}
	out, _ = human.mustOK("task", "events", "TASK-1", "--after", "0")
	if !strings.Contains(out, "actor=@") {
		t.Fatalf("expected actor=@<handle> in task events text output:\n%s", out)
	}
	lastEventID := evList.Events[len(evList.Events)-1].ID

	code, out, errStr := human.run("task", "wait", "TASK-1", "--after", "0", "--timeout-ms", "0")
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("wait hit: code=%d out=%q err=%q, want code=0", code, out, errStr)
	}
	code, out, errStr = human.run("task", "wait", "TASK-1", "--after", strconv.FormatInt(lastEventID, 10), "--timeout-ms", "0")
	if code != 2 || strings.TrimSpace(out) != "timeout" {
		t.Fatalf("wait timeout: code=%d out=%q err=%q, want code=2 out=timeout", code, out, errStr)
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

	var clearedT2 Task
	human.mustJSON(&clearedT2, "task", "patch", "TASK-2", "--clear-parent")
	if clearedT2.ParentTaskID != nil {
		t.Fatalf("expected parent_task_id nil after --clear-parent, got %v", *clearedT2.ParentTaskID)
	}
	var clearedT1 Task
	human.mustJSON(&clearedT1, "task", "patch", "TASK-1", "--clear-due", "--clear-start")
	if clearedT1.DueAt != nil || clearedT1.StartAt != nil {
		t.Fatalf("expected due_at/start_at nil after --clear-due/--clear-start, got due=%v start=%v", clearedT1.DueAt, clearedT1.StartAt)
	}
	var clearedLbl Label
	human.mustJSON(&clearedLbl, "label", "update", "bug", "--clear-color")
	if clearedLbl.Color != nil {
		t.Fatalf("expected label color nil after --clear-color, got %v", *clearedLbl.Color)
	}

	// 7. task bulk-complete
	out, _ = human.mustOK("task", "bulk-complete", "TASK-1", "TASK-2")
	if !strings.Contains(out, "ok TASK-1 -> done") || !strings.Contains(out, "ok TASK-2 -> done") {
		t.Fatalf("bulk-complete output unexpected:\n%s", out)
	}

	// 8. db backup
	backupPath := filepath.Join(t.TempDir(), "cli-backup.db")
	out, _ = human.mustOK("db", "backup", "--out", backupPath)
	if !strings.Contains(out, backupPath) {
		t.Fatalf("db backup output = %q", out)
	}
	bakDB, err := sql.Open("sqlite", "file:"+backupPath+"?mode=ro")
	if err != nil {
		t.Fatalf("open backup sqlite: %v", err)
	}
	defer bakDB.Close()
	var title string
	if err := bakDB.QueryRow(`SELECT title FROM tasks WHERE id = ?`, t1.ID).Scan(&title); err != nil || title != "Parent task edited" {
		t.Fatalf("backup task query: title=%q err=%v", title, err)
	}

	// 9. ref upsert, lookup, list, delete
	out, _ = human.mustOK("ref", "upsert", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "github", "--external-id", "org/repo#99", "--external-url", "https://github.com/org/repo/issues/99")
	if !strings.Contains(out, "github:org/repo#99 -> task") {
		t.Fatalf("ref upsert output = %q", out)
	}
	out, _ = human.mustOK("ref", "lookup", "--provider", "github", "--external-id", "org/repo#99")
	if !strings.Contains(out, "github:org/repo#99") {
		t.Fatalf("ref lookup output = %q", out)
	}
	var refsOut struct {
		ExternalRefs []ExternalRef `json:"external_refs"`
	}
	human.mustJSON(&refsOut, "ref", "list", "--entity-type", "task", "--entity-id", "TASK-1")
	if len(refsOut.ExternalRefs) != 1 {
		t.Fatalf("ref list len=%d, want 1", len(refsOut.ExternalRefs))
	}
	out, _ = human.mustOK("ref", "delete", "--entity-type", "task", "--entity-id", "TASK-1", "--provider", "github", "--external-id", "org/repo#99")
	if !strings.Contains(out, "deleted ref github:org/repo#99") {
		t.Fatalf("ref delete output = %q", out)
	}
}

func TestCLI_CrossProcessWaitAndAuditRegressions(t *testing.T) {
	workDir := t.TempDir()
	human := &cliRunner{
		t:              t,
		cwd:            workDir,
		gitAuthorEmail: "ada@example.com",
		gitAuthorName:  "Ada Lovelace",
	}
	claude := &cliRunner{
		t:              t,
		cwd:            workDir,
		gitAuthorEmail: "claude@agent.local",
		gitAuthorName:  "Claude",
	}

	human.mustOK("init", "--project", "XP", "--name", "Cross Proc")

	var t1 Task
	human.mustJSON(&t1, "task", "create", "--project", "XP", "--title", "Wait target")

	// Cross-process /wait: process A waits on TASK-1 after last_event_id with 5s timeout,
	// process B posts a comment 200ms later; process A must wake up and exit 0 well before 5s.
	type waitProcRes struct {
		code   int
		stdout string
		stderr string
		dur    time.Duration
	}
	waitCh := make(chan waitProcRes, 1)
	go func() {
		start := time.Now()
		code, out, errStr := human.run("--json", "task", "wait", "TASK-1", "--after", strconv.FormatInt(t1.LastEventID, 10), "--timeout-ms", "5000")
		waitCh <- waitProcRes{code: code, stdout: out, stderr: errStr, dur: time.Since(start)}
	}()

	time.Sleep(200 * time.Millisecond)
	claude.mustJSON(nil, "task", "comment", "TASK-1", "--body", "cross-proc")

	select {
	case wres := <-waitCh:
		if wres.code != 0 {
			t.Fatalf("cross-proc wait exited %d (want 0)\nstdout:\n%s\nstderr:\n%s", wres.code, wres.stdout, wres.stderr)
		}
		if wres.dur >= 3*time.Second {
			t.Fatalf("cross-proc wait took %v, expected wakeup well before 5s timeout", wres.dur)
		}
		var wr WaitResult
		if err := json.Unmarshal([]byte(wres.stdout), &wr); err != nil {
			t.Fatalf("wait stdout not valid JSON: %v\n%s", err, wres.stdout)
		}
		if wr.Reason != "event" || len(wr.Events) == 0 || !strings.Contains(wr.Events[0].Payload, "cross-proc") {
			t.Fatalf("unexpected cross-proc wait result: %+v", wr)
		}
	case <-time.After(4500 * time.Millisecond):
		t.Fatal("timed out waiting for cross-process CLI wait wakeup")
	}

	// Verify real binary --json flag/usage error, --blocked 0/bogus, bulk-complete exit 1, --q TASK-1.
	code, _, errStr := human.run("task", "list", "--bogus", "--json")
	if code != 2 {
		t.Fatalf("unknown flag code=%d, want 2", code)
	}
	var errJSON map[string]string
	if err := json.Unmarshal([]byte(errStr), &errJSON); err != nil || errJSON["code"] != "flag_error" {
		t.Fatalf("unknown flag --json stderr=%q, want valid JSON flag_error", errStr)
	}

	code, _, errStr = human.run("task", "list", "--blocked", "bogus", "--json")
	if code != 2 || !json.Valid([]byte(errStr)) {
		t.Fatalf("--blocked bogus code=%d stderr=%q, want code=2 valid JSON", code, errStr)
	}

	var qres TaskQueryResult
	human.mustJSON(&qres, "task", "list", "--project", "XP", "--blocked", "0")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ReadableID != "TASK-1" {
		t.Fatalf("--blocked 0 got %+v, want [TASK-1]", qres.Tasks)
	}

	human.mustJSON(&qres, "task", "list", "--project", "XP", "--q", "TASK-1")
	if len(qres.Tasks) != 1 || qres.Tasks[0].ReadableID != "TASK-1" {
		t.Fatalf("--q TASK-1 got %+v, want [TASK-1]", qres.Tasks)
	}

	code, out, _ := human.run("task", "bulk-complete", "TASK-1", "TASK-999")
	if code != 1 || !strings.Contains(out, "ok TASK-1 -> done") || !strings.Contains(out, "error (404 not_found)") {
		t.Fatalf("bulk-complete partial failure code=%d out=%q", code, out)
	}
}
