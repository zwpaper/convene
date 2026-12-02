package e2e_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

type (
	Problem          = httpapi.Problem
	Principal        = sqlcgen.Principal
	Actor            = sqlcgen.Actor
	Project          = sqlcgen.Project
	Label            = sqlcgen.Label
	ExternalRef      = sqlcgen.ExternalRef
	Task             = service.TaskView
	TaskQueryResult  = service.TaskQueryResult
	Event            = service.EventView
	WaitResult       = service.WaitResult
	BulkTaskResponse = service.BulkTaskResponse
)

type MeResponse struct {
	Actor     Actor     `json:"actor"`
	Principal Principal `json:"principal"`
}

var (
	conveneBin string
	binTempDir string
)

func TestMain(m *testing.M) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: find repo root: %v\n", err)
		os.Exit(1)
	}

	tmpDir, err := os.MkdirTemp("", "convene-e2e-bins-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: mkdtemp: %v\n", err)
		os.Exit(1)
	}
	binTempDir = tmpDir

	conveneBin = filepath.Join(tmpDir, "convene")
	if err := buildBinary(repoRoot, "./cmd/convene", conveneBin); err != nil {
		fmt.Fprintf(os.Stderr, "e2e setup: build convene: %v\n", err)
		_ = os.RemoveAll(tmpDir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(tmpDir)
	os.Exit(code)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found")
		}
		dir = parent
	}
}

func buildBinary(repoRoot, pkg, outPath string) error {
	cmd := exec.Command("go", "build", "-o", outPath, pkg)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, string(out))
	}
	return nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type serverHandle struct {
	t      *testing.T
	URL    string
	DBPath string
	PID    int

	cmd    *exec.Cmd
	logs   *syncBuffer
	waitCh chan error
	once   sync.Once
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func startServer(t *testing.T, extraFlags ...string) *serverHandle {
	t.Helper()

	addr := freeLoopbackAddr(t)
	dbPath := filepath.Join(t.TempDir(), "convene.db")

	args := []string{"serve", "--listen", addr, "--db", dbPath}
	args = append(args, extraFlags...)

	logs := &syncBuffer{}
	cmd := exec.Command(conveneBin, args...)
	cmd.Stdout = logs
	cmd.Stderr = logs

	if err := cmd.Start(); err != nil {
		t.Fatalf("start convene serve: %v", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
		close(waitCh)
	}()

	h := &serverHandle{
		t:      t,
		URL:    "http://" + addr,
		DBPath: dbPath,
		PID:    cmd.Process.Pid,
		cmd:    cmd,
		logs:   logs,
		waitCh: waitCh,
	}

	t.Cleanup(func() {
		err := h.Stop(syscall.SIGTERM)
		if t.Failed() {
			t.Logf("=== convene serve logs (pid=%d, stop_err=%v) ===\n%s", h.PID, err, h.Logs())
		}
	})

	// Poll GET /healthz until 200 or early exit.
	hc := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case err, ok := <-waitCh:
			if !ok {
				err = nil
			}
			t.Fatalf("convene serve exited before becoming healthy (err=%v)\nlogs:\n%s", err, h.Logs())
		default:
		}

		resp, err := hc.Get(h.URL + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return h
			}
		}

		if time.Now().After(deadline) {
			_ = h.Stop(syscall.SIGKILL)
			t.Fatalf("timed out waiting for %s/healthz\nlogs:\n%s", h.URL, h.Logs())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *serverHandle) Stop(sig os.Signal) error {
	var stopErr error
	s.once.Do(func() {
		if s.cmd == nil || s.cmd.Process == nil {
			return
		}
		if err := s.cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
			stopErr = err
			return
		}
		select {
		case err := <-s.waitCh:
			stopErr = err
		case <-time.After(10 * time.Second):
			_ = s.cmd.Process.Kill()
			stopErr = <-s.waitCh
			if stopErr == nil {
				stopErr = errors.New("killed after graceful shutdown timeout")
			}
		}
	})
	return stopErr
}

func (s *serverHandle) Logs() string {
	return s.logs.String()
}

type actorCreds struct {
	Actor   string
	Name    string
	Profile string
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func doHTTP(t *testing.T, baseURL, method, path string, actor *actorCreds, body any, headers map[string]string) *http.Response {
	t.Helper()

	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		case []byte:
			bodyReader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}

	req, err := http.NewRequest(method, baseURL+path, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest(%s %s): %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor != nil {
		if actor.Actor != "" {
			req.Header.Set("X-Actor", actor.Actor)
		}
		if actor.Name != "" {
			req.Header.Set("X-Actor-Name", actor.Name)
		}
		if actor.Profile != "" {
			req.Header.Set("X-Actor-Profile", actor.Profile)
		}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("http Do(%s %s): %v", method, path, err)
	}
	return resp
}

func readJSONResp(t *testing.T, resp *http.Response, dst any) []byte {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if dst != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", string(raw), err)
		}
	}
	return raw
}

func assertStatus(t *testing.T, resp *http.Response, want int, contextMsg string) {
	t.Helper()
	if resp.StatusCode != want {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("%s: status = %d, want %d; body = %s", contextMsg, resp.StatusCode, want, string(raw))
	}
}
