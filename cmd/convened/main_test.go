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
	"tailscale.com/ipn/ipnstate"
)

func TestRunDBBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "source.db")

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	now := time.Now().UnixMilli()
	pid, _ := store.NewUUIDv7()
	aid, _ := store.NewUUIDv7()
	projID, _ := store.NewUUIDv7()
	if err := st.WithWriteTx(ctx, func(q *sqlcgen.Queries) error {
		p, err := q.UpsertPrincipal(ctx, sqlcgen.UpsertPrincipalParams{
			ID: pid, Kind: "human", Source: "tailscale", ExternalID: "a@b",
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
		_, err = q.CreateProject(ctx, sqlcgen.CreateProjectParams{
			ID: projID, Key: "BAK", Name: "Backup", CreatedBy: a.ID, CreatedAt: now, UpdatedAt: now,
		})
		return err
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("st.Close: %v", err)
	}

	// Missing --out -> exit 2.
	if code := run([]string{"db", "backup", "--db", dbPath}); code != 2 {
		t.Fatalf("missing --out exit code = %d, want 2", code)
	}

	// Missing source db -> exit 1.
	if code := run([]string{"db", "backup", "--db", filepath.Join(dir, "missing.db"), "--out", filepath.Join(dir, "x.db")}); code != 1 {
		t.Fatalf("missing source db exit code = %d, want 1", code)
	}

	// Valid backup -> exit 0, backup DB contains seeded project.
	outPath := filepath.Join(dir, "backup.db")
	if code := run([]string{"db", "backup", "--db", dbPath, "--out", outPath}); code != 0 {
		t.Fatalf("db backup exit code = %d, want 0", code)
	}

	bakStore, err := store.Open(ctx, outPath)
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer bakStore.Close()
	proj, err := bakStore.ReadQueries().GetProjectByKey(ctx, "BAK")
	if err != nil || proj.Name != "Backup" {
		t.Fatalf("backup project mismatch: proj=%+v err=%v", proj, err)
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
			ID: pid, Kind: "human", Source: "tailscale", ExternalID: "a@b",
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
	api := httpapi.NewServer(st, svc, identity.Config{Tailscale: true})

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
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer sCancel()
		_ = httpSrv.Shutdown(sCtx)
	})

	baseURL := "http://" + ln.Addr().String()
	doReq := func(method, path string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, err := http.NewRequest(method, baseURL+path, &buf)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	pResp := doReq(http.MethodPost, "/api/v1/projects", map[string]any{"key": "SIG", "name": "Signal"})
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d", pResp.StatusCode)
	}

	tResp := doReq(http.MethodPost, "/api/v1/tasks", map[string]any{"project_id": "SIG", "title": "Long wait"})
	var task service.TaskView
	_ = json.NewDecoder(tResp.Body).Decode(&task)
	tResp.Body.Close()

	// Start a 30s /wait request; cancelling baseCtx must abort it immediately.
	waitDone := make(chan error, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/tasks/"+task.ReadableID+"/wait",
			bytes.NewBufferString(`{"after": 100, "timeout_ms": 30000}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			waitDone <- err
			return
		}
		resp.Body.Close()
		waitDone <- nil
	}()

	time.Sleep(60 * time.Millisecond)
	cancel()
	sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sCancel()
	if err := httpSrv.Shutdown(sCtx); err != nil {
		t.Fatalf("Shutdown with in-flight /wait failed: %v", err)
	}

	select {
	case <-waitDone:
	case <-time.After(1 * time.Second):
		t.Fatal("in-flight /wait did not terminate promptly after BaseContext cancellation")
	}
}

func TestGracefulShutdownWaitReturns503ShuttingDown(t *testing.T) {
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	defer shutdownCancel()
	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	dbPath := filepath.Join(t.TempDir(), "wait-503.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	brk := broker.New()
	svc := service.NewWithShutdown(st, brk, shutdownCtx.Done())
	api := httpapi.NewServer(st, svc, identity.Config{Tailscale: true})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	httpSrv := newHTTPServer(connCtx, ln.Addr().String(), api)
	go func() {
		_ = httpSrv.Serve(ln)
	}()
	t.Cleanup(func() {
		sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer sCancel()
		_ = httpSrv.Shutdown(sCtx)
	})

	baseURL := "http://" + ln.Addr().String()
	doReq := func(method, path string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, err := http.NewRequest(method, baseURL+path, &buf)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	pResp := doReq(http.MethodPost, "/api/v1/projects", map[string]any{"key": "S503", "name": "Shutdown 503"})
	pResp.Body.Close()
	if pResp.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d", pResp.StatusCode)
	}

	tResp := doReq(http.MethodPost, "/api/v1/tasks", map[string]any{"project_id": "S503", "title": "Wait 503"})
	var task service.TaskView
	_ = json.NewDecoder(tResp.Body).Decode(&task)
	tResp.Body.Close()

	type waitResult struct {
		status     int
		retryAfter string
		ct         string
		prob       httpapi.Problem
		err        error
	}
	waitCh := make(chan waitResult, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v1/tasks/"+task.ReadableID+"/wait",
			bytes.NewBufferString(`{"after": 100, "timeout_ms": 30000}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Tailscale-User-Login", "alice@example.com")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			waitCh <- waitResult{err: err}
			return
		}
		defer resp.Body.Close()
		var prob httpapi.Problem
		_ = json.NewDecoder(resp.Body).Decode(&prob)
		waitCh <- waitResult{
			status:     resp.StatusCode,
			retryAfter: resp.Header.Get("Retry-After"),
			ct:         resp.Header.Get("Content-Type"),
			prob:       prob,
		}
	}()

	time.Sleep(60 * time.Millisecond)
	shutdownCancel()

	select {
	case res := <-waitCh:
		if res.err != nil {
			t.Fatalf("wait request error: %v", res.err)
		}
		if res.status != http.StatusServiceUnavailable {
			t.Fatalf("wait status = %d, want 503", res.status)
		}
		if res.retryAfter != "2" {
			t.Fatalf("Retry-After = %q, want 2", res.retryAfter)
		}
		if res.prob.Code != "shutting_down" {
			t.Fatalf("problem code = %q, want shutting_down (prob=%+v)", res.prob.Code, res.prob)
		}
		if res.prob.Hint != "Server is shutting down; retry POST /api/v1/tasks/{ref}/wait from your last seen after event ID with backoff." {
			t.Fatalf("unexpected hint: %q", res.prob.Hint)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 503 shutting_down response")
	}

	sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer sCancel()
	if err := httpSrv.Shutdown(sCtx); err != nil {
		t.Fatalf("Shutdown error: %v", err)
	}
	connCancel()
}

func TestServerFlagValidation(t *testing.T) {
	t.Run("neither tailscale nor tsnet returns exit 2", func(t *testing.T) {
		var stderr bytes.Buffer
		code := runWithStderr([]string{}, &stderr)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%s", code, stderr.String())
		}
		msg := stderr.String()
		if !strings.Contains(msg, "--tailscale") || !strings.Contains(msg, "--tsnet") {
			t.Fatalf("expected error mentioning both --tailscale and --tsnet, got %q", msg)
		}
	})

	t.Run("both tailscale and tsnet returns exit 2", func(t *testing.T) {
		var stderr bytes.Buffer
		code := runWithStderr([]string{"--tailscale", "--tsnet"}, &stderr)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2; stderr=%s", code, stderr.String())
		}
		msg := stderr.String()
		if !strings.Contains(msg, "--tailscale") || !strings.Contains(msg, "--tsnet") {
			t.Fatalf("expected error mentioning --tailscale and --tsnet, got %q", msg)
		}
	})

	t.Run("empty tsnet-hostname returns exit 2", func(t *testing.T) {
		for _, val := range []string{"", "   "} {
			var stderr bytes.Buffer
			code := runWithStderr([]string{"--tsnet", "--tsnet-hostname", val}, &stderr)
			if code != 2 {
				t.Fatalf("hostname %q exit code = %d, want 2; stderr=%s", val, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "--tsnet-hostname") {
				t.Fatalf("expected error mentioning --tsnet-hostname, got %q", stderr.String())
			}
		}
	})

	t.Run("invalid tsnet-port returns exit 2", func(t *testing.T) {
		for _, port := range []string{"0", "65536", "-1"} {
			var stderr bytes.Buffer
			code := runWithStderr([]string{"--tsnet", "--tsnet-port", port}, &stderr)
			if code != 2 {
				t.Fatalf("port %s exit code = %d, want 2; stderr=%s", port, code, stderr.String())
			}
			if !strings.Contains(stderr.String(), "--tsnet-port") {
				t.Fatalf("expected error mentioning --tsnet-port, got %q", stderr.String())
			}
		}
	})
}

func TestHTTPSRedirectHandler(t *testing.T) {
	status := &ipnstate.Status{
		Self: &ipnstate.PeerStatus{
			DNSName: "convene.tailnet.ts.net.",
		},
	}
	h := newHTTPSRedirectHandler(status, []string{"convene.tailnet.ts.net"})

	cases := []struct {
		name    string
		host    string
		uri     string
		wantLoc string
	}{
		{
			name:    "plain host",
			host:    "convene.tailnet.ts.net",
			uri:     "/api/v1/me?foo=bar",
			wantLoc: "https://convene.tailnet.ts.net/api/v1/me?foo=bar",
		},
		{
			name:    "host with port 80",
			host:    "convene.tailnet.ts.net:80",
			uri:     "/healthz",
			wantLoc: "https://convene.tailnet.ts.net/healthz",
		},
		{
			name:    "empty host falls back to DNSName",
			host:    "",
			uri:     "/",
			wantLoc: "https://convene.tailnet.ts.net/",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.uri, nil)
			req.Host = tc.host
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusMovedPermanently {
				t.Fatalf("status = %d, want 301", rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tc.wantLoc {
				t.Fatalf("Location = %q, want %q", got, tc.wantLoc)
			}
		})
	}
}

func TestResolveWebUIAndNoUIFlag(t *testing.T) {
	if h, ok := resolveWebUI(true); ok || h != nil {
		t.Fatalf("resolveWebUI(true) = (%v, %v), want (nil, false)", h, ok)
	}

	// With --no-ui flag accepted by runWithStderr (still fails flag validation without --tailscale/--tsnet, exit 2).
	var stderr bytes.Buffer
	code := runWithStderr([]string{"--no-ui"}, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if strings.Contains(stderr.String(), "flag provided but not defined") {
		t.Fatalf("--no-ui flag not recognized: %s", stderr.String())
	}
}
