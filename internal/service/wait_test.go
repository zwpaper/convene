package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

func TestWaitForTaskEventsBoundedWaiterSemaphore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "wait-sem.db"))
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
	var actor sqlcgen.Actor
	var principal sqlcgen.Principal
	if err := st.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		var txErr error
		principal, txErr = q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID: pid, Kind: "human", Source: "tailscale", ExternalID: "a@b",
			Handle: "a", DisplayName: "A", CreatedAt: now, UpdatedAt: now,
		})
		if txErr != nil {
			return txErr
		}
		actor, txErr = q.UpsertActor(ctx, sqlcgen.UpsertActorParams{
			ID: aid, PrincipalID: principal.ID, Handle: "a", DisplayName: "A", CreatedAt: now, UpdatedAt: now,
		})
		return txErr
	}); err != nil {
		t.Fatalf("seed actor: %v", err)
	}

	caller := identity.Caller{Principal: principal, Actor: actor}
	svc := New(st, broker.New())

	if cap(svc.waitSem) != maxConcurrentWaiters || maxConcurrentWaiters != 512 {
		t.Fatalf("waitSem cap = %d (const=%d), want 512", cap(svc.waitSem), maxConcurrentWaiters)
	}

	if _, err := svc.CreateProject(ctx, caller, CreateProjectInput{Key: "SEM", Name: "Semaphore"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	created, err := svc.CreateTask(ctx, caller, CreateTaskInput{ProjectID: "SEM", Title: "Wait test"}, nil)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// Fill the 512-slot waiter semaphore.
	for i := 0; i < maxConcurrentWaiters; i++ {
		svc.waitSem <- struct{}{}
	}

	// Blocking wait must immediately fail with ErrTooManyWaiters.
	ms5000 := int64(5000)
	_, err = svc.WaitForTaskEvents(ctx, created.Task.ReadableID, created.Task.LastEventID, &ms5000)
	if !errors.Is(err, ErrTooManyWaiters) {
		t.Fatalf("WaitForTaskEvents when full err = %v, want ErrTooManyWaiters", err)
	}

	// Non-blocking poll (timeout_ms=0) and immediate hit (after=0) must still succeed without acquiring waitSem.
	ms0 := int64(0)
	if res, err := svc.WaitForTaskEvents(ctx, created.Task.ReadableID, created.Task.LastEventID, &ms0); err != nil || res.Reason != "timeout" {
		t.Fatalf("WaitForTaskEvents(timeout_ms=0) = (%+v, %v), want timeout", res, err)
	}
	if res, err := svc.WaitForTaskEvents(ctx, created.Task.ReadableID, 0, &ms5000); err != nil || res.Reason != "event" {
		t.Fatalf("WaitForTaskEvents(after=0) = (%+v, %v), want event", res, err)
	}

	// Release one slot; a short blocking wait should acquire and release cleanly.
	<-svc.waitSem
	ms20 := int64(20)
	if res, err := svc.WaitForTaskEvents(ctx, created.Task.ReadableID, created.Task.LastEventID, &ms20); err != nil || res.Reason != "timeout" {
		t.Fatalf("WaitForTaskEvents after freeing slot = (%+v, %v), want timeout", res, err)
	}
	if len(svc.waitSem) != maxConcurrentWaiters-1 {
		t.Fatalf("waitSem len = %d, want %d (slot must be released on return)", len(svc.waitSem), maxConcurrentWaiters-1)
	}

	// Drain remaining test tokens.
	for len(svc.waitSem) > 0 {
		<-svc.waitSem
	}
}
