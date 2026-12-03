package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close(): %v", err)
		}
	})
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("Migrate(): %v", err)
	}
	return s
}

func seedActorAndProject(t *testing.T, s *store.Store) (sqlcgen.Principal, sqlcgen.Actor, sqlcgen.Project) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UnixMilli()

	pid, err := store.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}
	aid, err := store.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}
	projID, err := store.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}

	var (
		principal sqlcgen.Principal
		actor     sqlcgen.Actor
		project   sqlcgen.Project
	)
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		principal, txErr = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID:          pid,
			Kind:        "human",
			Source:      "local",
			ExternalID:  "user-1",
			Handle:      "alice",
			DisplayName: "Alice",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		actor, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aid,
			PrincipalID: principal.ID,
			Profile:     nil,
			Handle:      "alice",
			DisplayName: "Alice",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		project, txErr = q.CreateProject(ctx, sqlcgen.CreateProjectParams{
			ID:          projID,
			Key:         "CONV",
			Name:        "Convene",
			Description: "Main project",
			CreatedBy:   actor.ID,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("seedActorAndProject: %v", err)
	}
	return principal, actor, project
}

func createTaskHelper(
	t *testing.T,
	s *store.Store,
	projectID string,
	actorID string,
	title string,
	description string,
	status string,
	priority int64,
	assigneeID *string,
	dueAt *int64,
	position float64,
	createdAt int64,
) sqlcgen.Task {
	t.Helper()
	ctx := context.Background()
	id, err := store.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}

	var task sqlcgen.Task
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		num, txErr := q.NextTaskNumber(ctx)
		if txErr != nil {
			return txErr
		}
		task, txErr = q.CreateTask(ctx, sqlcgen.CreateTaskParams{
			ID:          id,
			Number:      num,
			ProjectID:   projectID,
			Title:       title,
			Description: description,
			Status:      status,
			Priority:    priority,
			AssigneeID:  assigneeID,
			DueAt:       dueAt,
			Position:    position,
			CreatedBy:   actorID,
			UpdatedBy:   actorID,
			CreatedAt:   createdAt,
			UpdatedAt:   createdAt,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("createTaskHelper(%q): %v", title, err)
	}
	return task
}

func TestOpenMigrateAndPragmas(t *testing.T) {
	ctx := context.Background()

	if _, err := store.Open(ctx, ":memory:?cache=shared"); err == nil {
		t.Fatal("expected Open with :memory:?cache=shared to fail")
	}

	idStr, err := store.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}
	parsed, err := uuid.Parse(idStr)
	if err != nil {
		t.Fatalf("uuid.Parse(%q): %v", idStr, err)
	}
	if parsed.Version() != 7 {
		t.Fatalf("expected UUID version 7, got %d", parsed.Version())
	}

	s := openTestStore(t)

	// Re-running Migrate must be idempotent.
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate(): %v", err)
	}

	// Verify PRAGMAs on both WriteDB and ReadDB.
	for name, db := range map[string]*sql.DB{"WriteDB": s.WriteDB, "ReadDB": s.ReadDB} {
		var journalMode string
		if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatalf("%s PRAGMA journal_mode: %v", name, err)
		}
		if journalMode != "wal" {
			t.Fatalf("%s journal_mode = %q, want wal", name, journalMode)
		}

		var fk int
		if err := db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatalf("%s PRAGMA foreign_keys: %v", name, err)
		}
		if fk != 1 {
			t.Fatalf("%s foreign_keys = %d, want 1", name, fk)
		}

		var busy int
		if err := db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busy); err != nil {
			t.Fatalf("%s PRAGMA busy_timeout: %v", name, err)
		}
		if busy != 5000 {
			t.Fatalf("%s busy_timeout = %d, want 5000", name, busy)
		}
	}
}

func TestPrincipalActor2DUpsert(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UnixMilli()

	pid1, _ := store.NewUUIDv7()
	pid2, _ := store.NewUUIDv7()
	aidNull1, _ := store.NewUUIDv7()
	aidNull2, _ := store.NewUUIDv7()
	aidRev1, _ := store.NewUUIDv7()
	aidRev2, _ := store.NewUUIDv7()
	aidCoder, _ := store.NewUUIDv7()

	var p1, p1Updated sqlcgen.Principal
	var aNull1, aNull2, aRev1, aRev2, aCoder sqlcgen.Actor

	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		p1, txErr = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID:          pid1,
			Kind:        "human",
			Source:      "github",
			ExternalID:  "gh-42",
			Handle:      "zw",
			DisplayName: "ZW",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		// Upsert same (source, external_id) with new ID & updated display_name: keeps original ID.
		p1Updated, txErr = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID:          pid2,
			Kind:        "human",
			Source:      "github",
			ExternalID:  "gh-42",
			Handle:      "zw-new",
			DisplayName: "ZW Updated",
			CreatedAt:   now + 10,
			UpdatedAt:   now + 10,
		})
		if txErr != nil {
			return txErr
		}

		// Upsert actor with profile = nil.
		aNull1, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aidNull1,
			PrincipalID: p1.ID,
			Profile:     nil,
			Handle:      "zw",
			DisplayName: "ZW Default",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		// Second upsert with profile = nil must conflict on (principal_id, COALESCE(profile, '')) and keep aidNull1!
		aNull2, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aidNull2,
			PrincipalID: p1.ID,
			Profile:     nil,
			Handle:      "zw",
			DisplayName: "ZW Default Updated",
			CreatedAt:   now + 10,
			UpdatedAt:   now + 10,
		})
		if txErr != nil {
			return txErr
		}

		// Named profiles for same principal are distinct actors.
		rev := "reviewer"
		aRev1, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aidRev1,
			PrincipalID: p1.ID,
			Profile:     &rev,
			Handle:      "zw-reviewer",
			DisplayName: "ZW Reviewer",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		if txErr != nil {
			return txErr
		}

		aRev2, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aidRev2,
			PrincipalID: p1.ID,
			Profile:     &rev,
			Handle:      "zw-reviewer",
			DisplayName: "ZW Reviewer v2",
			CreatedAt:   now + 10,
			UpdatedAt:   now + 10,
		})
		if txErr != nil {
			return txErr
		}

		coder := "coder"
		aCoder, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID:          aidCoder,
			PrincipalID: p1.ID,
			Profile:     &coder,
			Handle:      "zw-coder",
			DisplayName: "ZW Coder",
			CreatedAt:   now,
			UpdatedAt:   now,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("WithWriteTx: %v", err)
	}

	if p1Updated.ID != p1.ID || p1Updated.DisplayName != "ZW Updated" {
		t.Fatalf("principal upsert mismatch: got (%s, %s), want (%s, ZW Updated)", p1Updated.ID, p1Updated.DisplayName, p1.ID)
	}
	if aNull2.ID != aNull1.ID || aNull2.DisplayName != "ZW Default Updated" {
		t.Fatalf("null-profile actor upsert mismatch: got (%s, %s), want (%s, ZW Default Updated)", aNull2.ID, aNull2.DisplayName, aNull1.ID)
	}
	if aRev2.ID != aRev1.ID || aRev2.DisplayName != "ZW Reviewer v2" {
		t.Fatalf("named-profile actor upsert mismatch: got (%s, %s), want (%s, ZW Reviewer v2)", aRev2.ID, aRev2.DisplayName, aRev1.ID)
	}
	if aCoder.ID == aRev1.ID || aCoder.ID == aNull1.ID {
		t.Fatalf("expected distinct actor IDs across profiles")
	}

	actors, err := s.ReadQueries().ListActorsByPrincipal(ctx, p1.ID)
	if err != nil {
		t.Fatalf("ListActorsByPrincipal: %v", err)
	}
	if len(actors) != 3 {
		t.Fatalf("expected 3 actors for principal, got %d", len(actors))
	}

	gotNull, err := s.ReadQueries().GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
		PrincipalID: p1.ID,
		Profile:     nil,
	})
	if err != nil || gotNull.ID != aNull1.ID {
		t.Fatalf("GetActorByPrincipalAndProfile(nil): got (%v, %v), want %s", gotNull.ID, err, aNull1.ID)
	}

	rev := "reviewer"
	gotRev, err := s.ReadQueries().GetActorByPrincipalAndProfile(ctx, sqlcgen.GetActorByPrincipalAndProfileParams{
		PrincipalID: p1.ID,
		Profile:     &rev,
	})
	if err != nil || gotRev.ID != aRev1.ID {
		t.Fatalf("GetActorByPrincipalAndProfile(reviewer): got (%v, %v), want %s", gotRev.ID, err, aRev1.ID)
	}
}

func TestNextTaskNumberAndTxRollback(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	var nums []int64
	for range 3 {
		err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
			n, txErr := q.NextTaskNumber(ctx)
			if txErr != nil {
				return txErr
			}
			nums = append(nums, n)
			return nil
		})
		if err != nil {
			t.Fatalf("NextTaskNumber tx: %v", err)
		}
	}
	if len(nums) != 3 || nums[0] != 1 || nums[1] != 2 || nums[2] != 3 {
		t.Fatalf("unexpected task numbers: %v", nums)
	}

	// Failing tx must roll back task_number_seq increment.
	sentinel := errors.New("abort tx")
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		n, txErr := q.NextTaskNumber(ctx)
		if txErr != nil {
			return txErr
		}
		if n != 4 {
			t.Fatalf("expected tentative number 4, got %d", n)
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	var nextAfterRollback int64
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		nextAfterRollback, txErr = q.NextTaskNumber(ctx)
		return txErr
	})
	if err != nil {
		t.Fatalf("NextTaskNumber after rollback: %v", err)
	}
	if nextAfterRollback != 4 {
		t.Fatalf("expected 4 after rollback, got %d", nextAfterRollback)
	}
}

func TestTaskOCCConflictAndSoftDelete(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	task := createTaskHelper(t, s, project.ID, actor.ID, "Initial title", "desc", "todo", 2, &actor.ID, nil, 1000, now)
	if task.Version != 1 {
		t.Fatalf("expected version 1, got %d", task.Version)
	}

	// Valid CAS update with version 1 -> version 2.
	var updated sqlcgen.Task
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		updated, txErr = q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			Title:       "Updated title",
			Description: "updated desc",
			Status:      "in_progress",
			Priority:    1,
			AssigneeID:  &actor.ID,
			Position:    1000,
			UpdatedBy:   actor.ID,
			UpdatedAt:   now + 100,
			ID:          task.ID,
			Version:     1,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("UpdateTaskOCC(v1): %v", err)
	}
	if updated.Version != 2 || updated.Title != "Updated title" {
		t.Fatalf("unexpected updated task: %+v", updated)
	}

	// Stale CAS update with version 1 -> sql.ErrNoRows.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		_, txErr := q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			Title:       "Stale overwrite",
			Description: "stale",
			Status:      "done",
			Priority:    0,
			Position:    1000,
			UpdatedBy:   actor.ID,
			UpdatedAt:   now + 200,
			ID:          task.ID,
			Version:     1,
		})
		return txErr
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows on stale OCC update, got %v", err)
	}

	// Stale soft delete with version 1 fails; version 2 succeeds.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		delAt := now + 300
		_, txErr := q.SoftDeleteTask(ctx, sqlcgen.SoftDeleteTaskParams{
			DeletedAt: &delAt,
			UpdatedBy: actor.ID,
			UpdatedAt: delAt,
			ID:        task.ID,
			Version:   1,
		})
		return txErr
	})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows on stale SoftDeleteTask, got %v", err)
	}

	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		delAt := now + 400
		_, txErr := q.SoftDeleteTask(ctx, sqlcgen.SoftDeleteTaskParams{
			DeletedAt: &delAt,
			UpdatedBy: actor.ID,
			UpdatedAt: delAt,
			ID:        task.ID,
			Version:   2,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("SoftDeleteTask(v2): %v", err)
	}

	if _, err := s.ReadQueries().GetTaskByID(ctx, task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected GetTaskByID to return sql.ErrNoRows after soft delete, got %v", err)
	}
}

func TestDependencyCycleDetectionAndBlockedFilter(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	taskA := createTaskHelper(t, s, project.ID, actor.ID, "Task A", "", "todo", 1, nil, nil, 1000, now)
	taskB := createTaskHelper(t, s, project.ID, actor.ID, "Task B", "", "todo", 1, nil, nil, 2000, now+1)
	taskC := createTaskHelper(t, s, project.ID, actor.ID, "Task C", "", "done", 1, nil, nil, 3000, now+2)
	taskD := createTaskHelper(t, s, project.ID, actor.ID, "Task D", "", "todo", 1, nil, nil, 4000, now+3)

	// Self-dependency check via CTE.
	selfCycle, err := s.ReadQueries().CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
		TaskID:          taskA.ID,
		DependsOnTaskID: taskA.ID,
	})
	if err != nil {
		t.Fatalf("CheckDependencyCycle(self): %v", err)
	}
	if !selfCycle {
		t.Fatal("expected self-dependency to report cycle=true")
	}

	// Self-dependency also rejected by DB CHECK constraint.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		_, txErr := q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          taskA.ID,
			DependsOnTaskID: taskA.ID,
			CreatedAt:       now,
		})
		return txErr
	})
	if err == nil {
		t.Fatal("expected CHECK(task_id <> depends_on_task_id) error")
	}

	// Add A -> B and B -> C.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		hasCycle, txErr := q.CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
			TaskID:          taskA.ID,
			DependsOnTaskID: taskB.ID,
		})
		if txErr != nil || hasCycle {
			t.Fatalf("unexpected cycle A->B: hasCycle=%v err=%v", hasCycle, txErr)
		}
		if _, txErr = q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          taskA.ID,
			DependsOnTaskID: taskB.ID,
			CreatedAt:       now,
		}); txErr != nil {
			return txErr
		}

		hasCycle, txErr = q.CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
			TaskID:          taskB.ID,
			DependsOnTaskID: taskC.ID,
		})
		if txErr != nil || hasCycle {
			t.Fatalf("unexpected cycle B->C: hasCycle=%v err=%v", hasCycle, txErr)
		}
		_, txErr = q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          taskB.ID,
			DependsOnTaskID: taskC.ID,
			CreatedAt:       now,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("add dependencies: %v", err)
	}

	// Transitive cycle: C -> A would create C -> A -> B -> C.
	cycleCA, err := s.ReadQueries().CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
		TaskID:          taskC.ID,
		DependsOnTaskID: taskA.ID,
	})
	if err != nil {
		t.Fatalf("CheckDependencyCycle(C->A): %v", err)
	}
	if !cycleCA {
		t.Fatal("expected C->A to detect transitive cycle")
	}

	// 2-hop cycle: B -> A.
	cycleBA, err := s.ReadQueries().CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
		TaskID:          taskB.ID,
		DependsOnTaskID: taskA.ID,
	})
	if err != nil {
		t.Fatalf("CheckDependencyCycle(B->A): %v", err)
	}
	if !cycleBA {
		t.Fatal("expected B->A to detect cycle")
	}

	// Non-cycle: A -> D.
	cycleAD, err := s.ReadQueries().CheckDependencyCycle(ctx, sqlcgen.CheckDependencyCycleParams{
		TaskID:          taskA.ID,
		DependsOnTaskID: taskD.ID,
	})
	if err != nil {
		t.Fatalf("CheckDependencyCycle(A->D): %v", err)
	}
	if cycleAD {
		t.Fatal("expected A->D to not be a cycle")
	}

	// Blocked state: A depends on B (todo) -> blocked; B depends on C (done) -> not blocked.
	aBlocked, err := s.ReadQueries().IsTaskBlocked(ctx, taskA.ID)
	if err != nil {
		t.Fatalf("IsTaskBlocked(A): %v", err)
	}
	if !aBlocked {
		t.Fatal("expected task A to be blocked while B is todo")
	}
	bBlocked, err := s.ReadQueries().IsTaskBlocked(ctx, taskB.ID)
	if err != nil {
		t.Fatalf("IsTaskBlocked(B): %v", err)
	}
	if bBlocked {
		t.Fatal("expected task B to be unblocked because C is done")
	}

	// QueryTasks(Blocked: true) returns only A.
	blockedTrue := true
	resBlocked, err := s.QueryTasks(ctx, store.TaskQuery{
		ProjectID: project.ID,
		Blocked:   &blockedTrue,
	})
	if err != nil {
		t.Fatalf("QueryTasks(Blocked=true): %v", err)
	}
	if len(resBlocked.Tasks) != 1 || resBlocked.Tasks[0].ID != taskA.ID || !resBlocked.Tasks[0].IsBlocked {
		t.Fatalf("expected only task A in blocked=true results, got %+v", resBlocked.Tasks)
	}

	// QueryTasks(Blocked: false) with IncludeClosed returns B, C, D.
	blockedFalse := false
	resUnblocked, err := s.QueryTasks(ctx, store.TaskQuery{
		ProjectID:     project.ID,
		Blocked:       &blockedFalse,
		IncludeClosed: true,
		Sort:          "number:asc",
	})
	if err != nil {
		t.Fatalf("QueryTasks(Blocked=false): %v", err)
	}
	if len(resUnblocked.Tasks) != 3 {
		t.Fatalf("expected 3 unblocked tasks, got %d", len(resUnblocked.Tasks))
	}
	for _, row := range resUnblocked.Tasks {
		if row.IsBlocked {
			t.Fatalf("expected IsBlocked=false for %s", row.Title)
		}
	}

	// Complete task B -> A becomes unblocked.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		doneAt := now + 500
		_, txErr := q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			Title:       taskB.Title,
			Description: taskB.Description,
			Status:      "done",
			Priority:    taskB.Priority,
			Position:    taskB.Position,
			UpdatedBy:   actor.ID,
			UpdatedAt:   doneAt,
			CompletedAt: &doneAt,
			ID:          taskB.ID,
			Version:     taskB.Version,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("complete task B: %v", err)
	}

	resAfterDone, err := s.QueryTasks(ctx, store.TaskQuery{
		ProjectID: project.ID,
		Blocked:   &blockedTrue,
	})
	if err != nil {
		t.Fatalf("QueryTasks(Blocked=true) after done: %v", err)
	}
	if len(resAfterDone.Tasks) != 0 {
		t.Fatalf("expected 0 blocked tasks after B done, got %d", len(resAfterDone.Tasks))
	}
}

func TestFTS5SearchAndDynamicQueryTasks(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)

	baseTime := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	nowMs := baseTime.UnixMilli()
	overdueDue := baseTime.Add(-2 * time.Hour).UnixMilli()
	todayDue := baseTime.Add(3 * time.Hour).UnixMilli()
	weekDue := baseTime.AddDate(0, 0, 4).UnixMilli()
	monthDue := baseTime.AddDate(0, 0, 20).UnixMilli()

	t1 := createTaskHelper(t, s, project.ID, actor.ID, "Implement OAuth callback", "Verify PKCE state token", "in_progress", 1, &actor.ID, &overdueDue, 100, nowMs)
	t2 := createTaskHelper(t, s, project.ID, actor.ID, "Database vacuum", "SQLite WAL maintenance", "todo", 2, nil, &todayDue, 200, nowMs+1)
	t3 := createTaskHelper(t, s, project.ID, actor.ID, "Write API docs", "Document query endpoint", "todo", 3, &actor.ID, &weekDue, 300, nowMs+2)
	t4 := createTaskHelper(t, s, project.ID, actor.ID, "Quarterly review", "Roadmap planning", "backlog", 4, nil, &monthDue, 400, nowMs+3)
	t5 := createTaskHelper(t, s, project.ID, actor.ID, "Unscheduled task", "No due date", "todo", 0, nil, nil, 500, nowMs+4)

	// Attach labels: t1 has [auth, urgent], t2 has [urgent].
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		l1ID, _ := store.NewUUIDv7()
		l2ID, _ := store.NewUUIDv7()
		l1, txErr := q.UpsertLabel(ctx, sqlcgen.UpsertLabelParams{ID: l1ID, Name: "auth", CreatedAt: nowMs})
		if txErr != nil {
			return txErr
		}
		l2, txErr := q.UpsertLabel(ctx, sqlcgen.UpsertLabelParams{ID: l2ID, Name: "urgent", CreatedAt: nowMs})
		if txErr != nil {
			return txErr
		}
		if _, txErr := q.AttachTaskLabel(ctx, sqlcgen.AttachTaskLabelParams{TaskID: t1.ID, LabelID: l1.ID}); txErr != nil {
			return txErr
		}
		if _, txErr := q.AttachTaskLabel(ctx, sqlcgen.AttachTaskLabelParams{TaskID: t1.ID, LabelID: l2.ID}); txErr != nil {
			return txErr
		}
		_, txErr = q.AttachTaskLabel(ctx, sqlcgen.AttachTaskLabelParams{TaskID: t2.ID, LabelID: l2.ID})
		return txErr
	})
	if err != nil {
		t.Fatalf("attach labels: %v", err)
	}

	// FTS5 search on title/description.
	ftsRes, err := s.QueryTasks(ctx, store.TaskQuery{Query: "PKCE"})
	if err != nil {
		t.Fatalf("QueryTasks(PKCE): %v", err)
	}
	if len(ftsRes.Tasks) != 1 || ftsRes.Tasks[0].ID != t1.ID {
		t.Fatalf("expected [t1] for FTS5 PKCE, got %+v", ftsRes.Tasks)
	}

	// Update t1 title/description -> FTS5 update trigger updates index.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		_, txErr := q.UpdateTaskOCC(ctx, sqlcgen.UpdateTaskOCCParams{
			Title:       "Implement SAML callback",
			Description: "Verify assertion signature",
			Status:      t1.Status,
			Priority:    t1.Priority,
			AssigneeID:  t1.AssigneeID,
			DueAt:       t1.DueAt,
			Position:    t1.Position,
			UpdatedBy:   actor.ID,
			UpdatedAt:   nowMs + 100,
			ID:          t1.ID,
			Version:     t1.Version,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("UpdateTaskOCC for FTS5: %v", err)
	}

	oldFts, err := s.QueryTasks(ctx, store.TaskQuery{Query: "PKCE"})
	if err != nil {
		t.Fatalf("QueryTasks(old PKCE): %v", err)
	}
	if len(oldFts.Tasks) != 0 {
		t.Fatalf("expected 0 results for stale FTS term PKCE, got %d", len(oldFts.Tasks))
	}

	newFts, err := s.QueryTasks(ctx, store.TaskQuery{Query: "SAML"})
	if err != nil {
		t.Fatalf("QueryTasks(new SAML): %v", err)
	}
	if len(newFts.Tasks) != 1 || newFts.Tasks[0].ID != t1.ID {
		t.Fatalf("expected [t1] for FTS5 SAML, got %+v", newFts.Tasks)
	}

	// TagMode any vs all.
	anyRes, err := s.QueryTasks(ctx, store.TaskQuery{Tags: []string{"auth", "urgent"}, TagMode: "any"})
	if err != nil || len(anyRes.Tasks) != 2 {
		t.Fatalf("TagMode=any: got %d tasks, err=%v", len(anyRes.Tasks), err)
	}
	allRes, err := s.QueryTasks(ctx, store.TaskQuery{Tags: []string{"auth", "urgent"}, TagMode: "all"})
	if err != nil || len(allRes.Tasks) != 1 || allRes.Tasks[0].ID != t1.ID {
		t.Fatalf("TagMode=all: got %+v, err=%v", allRes.Tasks, err)
	}

	// Unassigned vs AssigneeID.
	unassignedRes, err := s.QueryTasks(ctx, store.TaskQuery{Unassigned: true})
	if err != nil || len(unassignedRes.Tasks) != 3 {
		t.Fatalf("Unassigned=true: got %d tasks, err=%v", len(unassignedRes.Tasks), err)
	}
	assignedRes, err := s.QueryTasks(ctx, store.TaskQuery{AssigneeID: actor.ID})
	if err != nil || len(assignedRes.Tasks) != 2 {
		t.Fatalf("AssigneeID: got %d tasks, err=%v", len(assignedRes.Tasks), err)
	}

	// Due windows.
	for _, tc := range []struct {
		due  string
		want int
	}{
		{"overdue", 1},
		{"today", 2}, // overdueDue and todayDue are both on baseTime's UTC date
		{"week", 3},  // overdueDue, todayDue, weekDue
		{"month", 4}, // overdueDue, todayDue, weekDue, monthDue
	} {
		r, err := s.QueryTasks(ctx, store.TaskQuery{Due: tc.due, Now: &nowMs})
		if err != nil {
			t.Fatalf("Due=%s: %v", tc.due, err)
		}
		if len(r.Tasks) != tc.want {
			t.Fatalf("Due=%s: got %d tasks, want %d", tc.due, len(r.Tasks), tc.want)
		}
	}

	// Keyset pagination with nullable due_at ASC across 3 pages (2 per page = 2+2+1).
	var seenIDs []string
	cursor := ""
	for page := 0; page < 3; page++ {
		pageRes, err := s.QueryTasks(ctx, store.TaskQuery{
			Sort:   "due_at:asc",
			Limit:  2,
			Cursor: cursor,
		})
		if err != nil {
			t.Fatalf("page %d QueryTasks: %v", page, err)
		}
		for _, row := range pageRes.Tasks {
			seenIDs = append(seenIDs, row.ID)
		}
		if page < 2 && !pageRes.HasMore {
			t.Fatalf("page %d expected HasMore=true", page)
		}
		if page == 2 && pageRes.HasMore {
			t.Fatalf("page %d expected HasMore=false", page)
		}
		cursor = pageRes.NextCursor
	}
	// First item in due_at ASC (NULLs first in SQLite) must be t5, then t1, t2, t3, t4.
	wantOrder := []string{t5.ID, t1.ID, t2.ID, t3.ID, t4.ID}
	if len(seenIDs) != len(wantOrder) {
		t.Fatalf("paginated count = %d, want %d", len(seenIDs), len(wantOrder))
	}
	for i := range wantOrder {
		if seenIDs[i] != wantOrder[i] {
			t.Fatalf("paginated[%d] = %s, want %s (full: %v)", i, seenIDs[i], wantOrder[i], seenIDs)
		}
	}

	// Reject disallowed sort column.
	if _, err := s.QueryTasks(ctx, store.TaskQuery{Sort: "title:asc"}); err == nil {
		t.Fatal("expected error for non-whitelisted sort column")
	}
}

func TestFTS5SafeSearchEdgeCases(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	t1 := createTaskHelper(t, s, project.ID, actor.ID, "Fix TASK-12 regression", "Handle foo-bar and a:b syntax", "todo", 1, nil, nil, 100, now)
	t2 := createTaskHelper(t, s, project.ID, actor.ID, `Handle "unclosed quote`, "Boolean AND OR NOT keywords", "todo", 1, nil, nil, 200, now+1)

	cases := []struct {
		name   string
		query  string
		wantID string
	}{
		{name: "hyphenated task ref", query: "TASK-12", wantID: t1.ID},
		{name: "hyphenated words", query: "foo-bar", wantID: t1.ID},
		{name: "colon operator", query: "a:b", wantID: t1.ID},
		{name: "unclosed quote", query: `"unclosed`, wantID: t2.ID},
		{name: "boolean keywords", query: "AND OR NOT", wantID: t2.ID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := s.QueryTasks(ctx, store.TaskQuery{Query: tc.query})
			if err != nil {
				t.Fatalf("QueryTasks(%q) unexpected error: %v", tc.query, err)
			}
			if len(res.Tasks) != 1 || res.Tasks[0].ID != tc.wantID {
				t.Fatalf("QueryTasks(%q) = %+v, want task %s", tc.query, res.Tasks, tc.wantID)
			}
		})
	}

	// Additional punctuation / quote-only queries must never error with 500.
	for _, q := range []string{`""`, `"`, `*`, `(foo)`, `^bar`} {
		if _, err := s.QueryTasks(ctx, store.TaskQuery{Query: q}); err != nil && !errors.Is(err, store.ErrInvalidQuery) {
			t.Fatalf("QueryTasks(%q) unexpected non-ErrInvalidQuery error: %v", q, err)
		}
	}
}

func TestDefaultQueryClosedDeferredTimezoneAndHierarchy(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)

	// 2026-05-10 22:00:00 UTC -> in America/New_York (UTC-4) it's 2026-05-10 18:00;
	// in Asia/Tokyo (UTC+9) it's 2026-05-11 07:00!
	nowTime := time.Date(2026, 5, 10, 22, 0, 0, 0, time.UTC)
	nowMs := nowTime.UnixMilli()

	// Due at 2026-05-11 02:00:00 UTC -> May 10 22:00 in New York ("today" in NY), May 11 11:00 in Tokyo ("today" in Tokyo, NOT today in UTC).
	dueNYToday := time.Date(2026, 5, 11, 2, 0, 0, 0, time.UTC).UnixMilli()

	tOpen := createTaskHelper(t, s, project.ID, actor.ID, "Open ready", "", "todo", 1, nil, &dueNYToday, 100, nowMs)
	tDone := createTaskHelper(t, s, project.ID, actor.ID, "Done task", "", "done", 1, nil, nil, 200, nowMs+1)
	tCancelled := createTaskHelper(t, s, project.ID, actor.ID, "Cancelled task", "", "cancelled", 1, nil, nil, 300, nowMs+2)

	// Deferred task with start_at in future.
	futureStart := nowMs + 3600_000
	futureID, _ := store.NewUUIDv7()
	var tDeferred sqlcgen.Task
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.NextTaskNumber(ctx)
		if err != nil {
			return err
		}
		tDeferred, err = q.CreateTask(ctx, sqlcgen.CreateTaskParams{
			ID:        futureID,
			Number:    n,
			ProjectID: project.ID,
			Title:     "Deferred task",
			Status:    "todo",
			Priority:  1,
			StartAt:   &futureStart,
			Position:  400,
			CreatedBy: actor.ID,
			UpdatedBy: actor.ID,
			CreatedAt: nowMs + 3,
			UpdatedAt: nowMs + 3,
		})
		return err
	})
	if err != nil {
		t.Fatalf("create deferred task: %v", err)
	}

	// Default query excludes done, cancelled, AND future-deferred tasks.
	defRes, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, Now: &nowMs})
	if err != nil {
		t.Fatalf("default QueryTasks: %v", err)
	}
	if len(defRes.Tasks) != 1 || defRes.Tasks[0].ID != tOpen.ID {
		t.Fatalf("default QueryTasks = %+v, want [%s]", defRes.Tasks, tOpen.ID)
	}

	// IncludeClosed=true includes done & cancelled.
	closedRes, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, IncludeClosed: true, Now: &nowMs})
	if err != nil || len(closedRes.Tasks) != 3 {
		t.Fatalf("IncludeClosed=true = (%d, %v), want 3", len(closedRes.Tasks), err)
	}
	_ = tDone
	_ = tCancelled

	// IncludeDeferred=true includes tDeferred.
	incDefRes, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, IncludeDeferred: true, Now: &nowMs})
	if err != nil || len(incDefRes.Tasks) != 2 {
		t.Fatalf("IncludeDeferred=true = (%d, %v), want 2", len(incDefRes.Tasks), err)
	}

	// Deferred=true returns only tDeferred.
	defTrue := true
	onlyDefRes, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, Deferred: &defTrue, Now: &nowMs})
	if err != nil || len(onlyDefRes.Tasks) != 1 || onlyDefRes.Tasks[0].ID != tDeferred.ID {
		t.Fatalf("Deferred=true = (%+v, %v), want [%s]", onlyDefRes.Tasks, err, tDeferred.ID)
	}

	// Timezone-aware due=today: UTC excludes dueNYToday; America/New_York includes it!
	utcToday, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, Due: "today", TZ: "UTC", Now: &nowMs})
	if err != nil || len(utcToday.Tasks) != 0 {
		t.Fatalf("UTC due=today = (%d, %v), want 0", len(utcToday.Tasks), err)
	}
	nyToday, err := s.QueryTasks(ctx, store.TaskQuery{ProjectID: project.ID, Due: "today", TZ: "America/New_York", Now: &nowMs})
	if err != nil || len(nyToday.Tasks) != 1 || nyToday.Tasks[0].ID != tOpen.ID {
		t.Fatalf("America/New_York due=today = (%+v, %v), want [%s]", nyToday.Tasks, err, tOpen.ID)
	}

	// Invalid tz returns ErrInvalidQuery.
	if _, err := s.QueryTasks(ctx, store.TaskQuery{TZ: "Mars/Olympus"}); !errors.Is(err, store.ErrInvalidQuery) {
		t.Fatalf("expected ErrInvalidQuery for invalid tz, got %v", err)
	}
}

func TestEventsTimelineAndExternalRefsAndIdempotency(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	task := createTaskHelper(t, s, project.ID, actor.ID, "Eventful task", "", "todo", 1, nil, nil, 1000, now)

	var e1, e2, e3 sqlcgen.Event
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		e1, txErr = q.AppendEvent(ctx, sqlcgen.AppendEventParams{
			Type:       "task.created",
			EntityType: "task",
			EntityID:   task.ID,
			TaskID:     &task.ID,
			ActorID:    actor.ID,
			Category:   "activity",
			Payload:    `{"title":"Eventful task"}`,
			CreatedAt:  now,
		})
		if txErr != nil {
			return txErr
		}
		e2, txErr = q.AppendEvent(ctx, sqlcgen.AppendEventParams{
			Type:       "task.comment",
			EntityType: "task",
			EntityID:   task.ID,
			TaskID:     &task.ID,
			ActorID:    actor.ID,
			Category:   "comment",
			Payload:    `{"body":"Looks good"}`,
			CreatedAt:  now + 10,
		})
		if txErr != nil {
			return txErr
		}
		e3, txErr = q.AppendEvent(ctx, sqlcgen.AppendEventParams{
			Type:       "task.synced",
			EntityType: "task",
			EntityID:   task.ID,
			TaskID:     &task.ID,
			ActorID:    actor.ID,
			Category:   "system",
			Payload:    `{"provider":"github"}`,
			CreatedAt:  now + 20,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("append events: %v", err)
	}

	// List all task events after e1.ID.
	afterE1, err := s.ReadQueries().ListTaskEvents(ctx, sqlcgen.ListTaskEventsParams{
		TaskID:     task.ID,
		AfterID:    e1.ID,
		Category:   nil,
		LimitCount: 50,
	})
	if err != nil {
		t.Fatalf("ListTaskEvents(after e1): %v", err)
	}
	if len(afterE1) != 2 || afterE1[0].ID != e2.ID || afterE1[1].ID != e3.ID {
		t.Fatalf("unexpected events after e1: %+v", afterE1)
	}

	// Filter by category="comment".
	commentCat := "comment"
	comments, err := s.ReadQueries().ListTaskEvents(ctx, sqlcgen.ListTaskEventsParams{
		TaskID:     task.ID,
		AfterID:    0,
		Category:   &commentCat,
		LimitCount: 50,
	})
	if err != nil {
		t.Fatalf("ListTaskEvents(comment): %v", err)
	}
	if len(comments) != 1 || comments[0].ID != e2.ID {
		t.Fatalf("unexpected comment events: %+v", comments)
	}

	// External refs upsert & reverse lookup.
	url1 := "https://github.com/zwpaper/convene/issues/42"
	url2 := "https://github.com/zwpaper/convene/issues/42#updated"
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if _, txErr := q.UpsertExternalRef(ctx, sqlcgen.UpsertExternalRefParams{
			EntityType:  "task",
			EntityID:    task.ID,
			Provider:    "github",
			ExternalID:  "zwpaper/convene#42",
			ExternalUrl: &url1,
			Metadata:    `{"state":"open"}`,
			CreatedAt:   now,
			UpdatedAt:   now,
		}); txErr != nil {
			return txErr
		}
		_, txErr := q.UpsertExternalRef(ctx, sqlcgen.UpsertExternalRefParams{
			EntityType:  "task",
			EntityID:    task.ID,
			Provider:    "github",
			ExternalID:  "zwpaper/convene#42",
			ExternalUrl: &url2,
			Metadata:    `{"state":"closed"}`,
			CreatedAt:   now,
			UpdatedAt:   now + 100,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("UpsertExternalRef: %v", err)
	}

	revRef, err := s.ReadQueries().GetExternalRefByProviderID(ctx, sqlcgen.GetExternalRefByProviderIDParams{
		Provider:   "github",
		ExternalID: "zwpaper/convene#42",
		EntityType: "task",
	})
	if err != nil {
		t.Fatalf("GetExternalRefByProviderID: %v", err)
	}
	if revRef.EntityID != task.ID || revRef.ExternalUrl == nil || *revRef.ExternalUrl != url2 || revRef.Metadata != `{"state":"closed"}` {
		t.Fatalf("unexpected reverse ref: %+v", revRef)
	}

	refs, err := s.ReadQueries().ListExternalRefsByEntity(ctx, sqlcgen.ListExternalRefsByEntityParams{
		EntityType: "task",
		EntityID:   task.ID,
	})
	if err != nil || len(refs) != 1 {
		t.Fatalf("ListExternalRefsByEntity: got (%d, %v)", len(refs), err)
	}

	// Idempotency keys insert + get.
	err = s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		_, txErr := q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
			ActorID:        actor.ID,
			Key:            "idem-123",
			Method:         "POST",
			Path:           "/api/v1/tasks",
			RequestHash:    "sha256:abc",
			ResponseStatus: 201,
			ResponseBody:   `{"id":"` + task.ID + `"}`,
			CreatedAt:      now,
		})
		return txErr
	})
	if err != nil {
		t.Fatalf("InsertIdempotencyKey: %v", err)
	}

	idem, err := s.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
		ActorID: actor.ID,
		Key:     "idem-123",
	})
	if err != nil || idem.ResponseStatus != 201 || idem.RequestHash != "sha256:abc" {
		t.Fatalf("GetIdempotencyKey: got (%+v, %v)", idem, err)
	}
}

func TestPingPruneIdempotencyAndBackupTo(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	// Verify idx_idempotency_keys_created_at exists from migration 00002.
	var idxName string
	if err := s.ReadDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND name='idx_idempotency_keys_created_at'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_idempotency_keys_created_at index: %v", err)
	}

	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping(): %v", err)
	}

	task := createTaskHelper(t, s, project.ID, actor.ID, "Backup target", "", "todo", 1, nil, nil, 1000, now)

	// Insert an old event (must NEVER be pruned) and old + fresh idempotency keys.
	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.AppendEvent(ctx, sqlcgen.AppendEventParams{
			Type:       "task.created",
			EntityType: "task",
			EntityID:   task.ID,
			TaskID:     &task.ID,
			ActorID:    actor.ID,
			Category:   "activity",
			Payload:    `{}`,
			CreatedAt:  now - 100000,
		}); err != nil {
			return err
		}
		if _, err := q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
			ActorID:        actor.ID,
			Key:            "old-key",
			Method:         "POST",
			Path:           "/api/v1/tasks",
			RequestHash:    "h1",
			ResponseStatus: 201,
			ResponseBody:   `{}`,
			CreatedAt:      now - 5000,
		}); err != nil {
			return err
		}
		_, err := q.InsertIdempotencyKey(ctx, sqlcgen.InsertIdempotencyKeyParams{
			ActorID:        actor.ID,
			Key:            "fresh-key",
			Method:         "POST",
			Path:           "/api/v1/tasks",
			RequestHash:    "h2",
			ResponseStatus: 201,
			ResponseBody:   `{}`,
			CreatedAt:      now,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed prune data: %v", err)
	}

	pruned, err := s.PruneIdempotencyKeys(ctx, now-1000)
	if err != nil {
		t.Fatalf("PruneIdempotencyKeys: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}

	if _, err := s.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
		ActorID: actor.ID,
		Key:     "old-key",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected old-key deleted, got err=%v", err)
	}
	if _, err := s.ReadQueries().GetIdempotencyKey(ctx, sqlcgen.GetIdempotencyKeyParams{
		ActorID: actor.ID,
		Key:     "fresh-key",
	}); err != nil {
		t.Fatalf("expected fresh-key retained, got err=%v", err)
	}

	events, err := s.ReadQueries().ListTaskEvents(ctx, sqlcgen.ListTaskEventsParams{
		TaskID:     task.ID,
		AfterID:    0,
		LimitCount: 10,
	})
	if err != nil || len(events) != 1 {
		t.Fatalf("expected events never pruned, got len=%d err=%v", len(events), err)
	}

	// BackupTo validations.
	if err := s.BackupTo(ctx, ""); err == nil {
		t.Fatal("expected BackupTo empty path error")
	}
	dirPath := t.TempDir()
	if err := s.BackupTo(ctx, dirPath); err == nil {
		t.Fatal("expected BackupTo directory error")
	}
	nonEmpty := filepath.Join(dirPath, "existing.db")
	if err := os.WriteFile(nonEmpty, []byte("existing"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := s.BackupTo(ctx, nonEmpty); err == nil {
		t.Fatal("expected BackupTo existing non-empty file error")
	}

	// Valid BackupTo produces readable SQLite DB with same data.
	backupPath := filepath.Join(dirPath, "backup.db")
	if err := s.BackupTo(ctx, backupPath); err != nil {
		t.Fatalf("BackupTo: %v", err)
	}
	backupStore, err := store.Open(ctx, backupPath)
	if err != nil {
		t.Fatalf("Open backup: %v", err)
	}
	defer backupStore.Close()
	gotTask, err := backupStore.ReadQueries().GetTaskByID(ctx, task.ID)
	if err != nil || gotTask.Title != "Backup target" {
		t.Fatalf("backup task mismatch: got=%+v err=%v", gotTask, err)
	}
}

func TestListBlockedTaskIDsAndQueryStatusValidation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	// Invalid status in QueryTasks returns ErrInvalidQuery
	if _, err := s.QueryTasks(ctx, store.TaskQuery{
		Statuses: []string{"todo", "bogus"},
	}); !errors.Is(err, store.ErrInvalidQuery) {
		t.Fatalf("QueryTasks invalid status err = %v, want ErrInvalidQuery", err)
	}

	tOpen := createTaskHelper(t, s, project.ID, actor.ID, "Open blocker", "", "todo", 1, nil, nil, 1.0, now)
	tDone := createTaskHelper(t, s, project.ID, actor.ID, "Done blocker", "", "done", 1, nil, nil, 2.0, now)
	tBlocked := createTaskHelper(t, s, project.ID, actor.ID, "Blocked task", "", "todo", 1, nil, nil, 3.0, now)
	tUnblocked := createTaskHelper(t, s, project.ID, actor.ID, "Unblocked task", "", "todo", 1, nil, nil, 4.0, now)

	err := s.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		if _, err := q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          tBlocked.ID,
			DependsOnTaskID: tOpen.ID,
			CreatedAt:       now,
		}); err != nil {
			return err
		}
		_, err := q.AddTaskDependency(ctx, sqlcgen.AddTaskDependencyParams{
			TaskID:          tUnblocked.ID,
			DependsOnTaskID: tDone.ID,
			CreatedAt:       now,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed dependencies: %v", err)
	}

	blockedMap, err := s.ListBlockedTaskIDs(ctx, []string{tOpen.ID, tDone.ID, tBlocked.ID, tUnblocked.ID, tBlocked.ID})
	if err != nil {
		t.Fatalf("ListBlockedTaskIDs: %v", err)
	}
	if !blockedMap[tBlocked.ID] {
		t.Fatalf("expected %s to be blocked", tBlocked.ID)
	}
	if blockedMap[tUnblocked.ID] || blockedMap[tOpen.ID] || blockedMap[tDone.ID] {
		t.Fatalf("unexpected blocked tasks in map: %+v", blockedMap)
	}

	emptyMap, err := s.ListBlockedTaskIDs(ctx, nil)
	if err != nil || len(emptyMap) != 0 {
		t.Fatalf("ListBlockedTaskIDs(nil) = (%+v, %v)", emptyMap, err)
	}
}

func TestQueryValidationAndTaskRefSearch(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, actor, project := seedActorAndProject(t, s)
	now := time.Now().UnixMilli()

	t1 := createTaskHelper(t, s, project.ID, actor.ID, "First alpha task", "No number in text", "todo", 1, nil, nil, 1.0, now)
	_ = createTaskHelper(t, s, project.ID, actor.ID, "Second beta task", "Mentions TASK-99 in body", "todo", 2, nil, nil, 2.0, now+1)

	// Negative limit -> ErrInvalidQuery.
	if _, err := s.QueryTasks(ctx, store.TaskQuery{Limit: -1}); !errors.Is(err, store.ErrInvalidQuery) {
		t.Fatalf("QueryTasks(Limit: -1) err = %v, want ErrInvalidQuery", err)
	}

	// Out-of-range priorities -> ErrInvalidQuery.
	for _, badP := range []int64{-1, 5, 99} {
		if _, err := s.QueryTasks(ctx, store.TaskQuery{Priorities: []int64{badP}}); !errors.Is(err, store.ErrInvalidQuery) {
			t.Fatalf("QueryTasks(Priorities: [%d]) err = %v, want ErrInvalidQuery", badP, err)
		}
	}

	// TASK-n (case-insensitive) and #n search finds task by number even when title/description doesn't contain it.
	for _, q := range []string{"TASK-1", "task-1", "#1", "  TASK-1  "} {
		res, err := s.QueryTasks(ctx, store.TaskQuery{Query: q})
		if err != nil {
			t.Fatalf("QueryTasks(%q) err = %v", q, err)
		}
		if len(res.Tasks) != 1 || res.Tasks[0].ID != t1.ID {
			t.Fatalf("QueryTasks(%q) = %+v, want [%s]", q, res.Tasks, t1.ID)
		}
	}

	// TASK-99 still matches task 2 via FTS5 even though task 99 doesn't exist.
	res, err := s.QueryTasks(ctx, store.TaskQuery{Query: "TASK-99"})
	if err != nil {
		t.Fatalf("QueryTasks(TASK-99) err = %v", err)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].Number != 2 {
		t.Fatalf("QueryTasks(TASK-99) = %+v, want task #2", res.Tasks)
	}
}
