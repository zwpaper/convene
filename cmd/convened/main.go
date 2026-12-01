package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

const (
	defaultIdempotencyTTL    = 168 * time.Hour // 7 days
	idempotencyPruneInterval = 1 * time.Hour
	gracefulShutdownTimeout  = 10 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "db" {
		return runDB(args[1:])
	}
	return runServer(args)
}

func runDB(args []string) int {
	if len(args) == 0 || args[0] != "backup" {
		fmt.Fprintln(os.Stderr, "usage: convened db backup --db <path> --out <dest>")
		return 2
	}

	fs := flag.NewFlagSet("db backup", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var dbPath, outPath string
	fs.StringVar(&dbPath, "db", "./convene.db", "SQLite database file path")
	fs.StringVar(&outPath, "out", "", "Destination backup SQLite file path (required)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if strings.TrimSpace(dbPath) == "" || strings.TrimSpace(outPath) == "" {
		fmt.Fprintln(os.Stderr, "error: both --db and --out are required")
		return 2
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		slog.Error("source database unavailable", "db", dbPath, "error", err)
		return 1
	}
	if info.IsDir() {
		slog.Error("source database path is a directory", "db", dbPath)
		return 1
	}

	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		slog.Error("open store failed", "db", dbPath, "error", err)
		return 1
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Warn("close store failed", "error", err)
		}
	}()

	if err := st.BackupTo(ctx, outPath); err != nil {
		slog.Error("backup failed", "db", dbPath, "out", outPath, "error", err)
		return 1
	}

	slog.Info("database backup completed", "db", dbPath, "out", outPath)
	return 0
}

func runServer(args []string) int {
	var (
		listenAddr     string
		dbPath         string
		tailscaleMode  bool
		tailscaleHost  string
		idempotencyTTL time.Duration
	)

	fs := flag.NewFlagSet("convened", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&listenAddr, "listen", "127.0.0.1:8080", "HTTP listen address")
	fs.StringVar(&dbPath, "db", "./convene.db", "SQLite database file path")
	fs.BoolVar(&tailscaleMode, "tailscale", false, "Enable Tailscale identity header mode (required in v1)")
	fs.StringVar(&tailscaleHost, "tailscale-host", "", "Optional expected Host header for Tailscale mode")
	fs.DurationVar(&idempotencyTTL, "idempotency-ttl", defaultIdempotencyTTL, "Retention TTL for idempotency keys (0 disables pruning)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if !tailscaleMode {
		fmt.Fprintln(os.Stderr, "error: --tailscale is required in v1 (non-Tailscale identity mode is TBD)")
		return 2
	}
	if idempotencyTTL < 0 {
		fmt.Fprintln(os.Stderr, "error: --idempotency-ttl must be >= 0")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		slog.Error("open store failed", "db", dbPath, "error", err)
		return 1
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Warn("close store failed", "error", err)
		}
	}()

	if err := st.Migrate(ctx); err != nil {
		slog.Error("migrate store failed", "db", dbPath, "error", err)
		return 1
	}

	var prunerWG sync.WaitGroup
	if idempotencyTTL > 0 {
		startIdempotencyPruner(ctx, &prunerWG, st, idempotencyTTL, idempotencyPruneInterval)
	} else {
		slog.Info("idempotency key pruner disabled", "idempotency_ttl", idempotencyTTL.String())
	}

	brk := broker.New()
	svc := service.NewWithShutdown(st, brk, ctx.Done())
	api := httpapi.NewServer(st, svc, identity.Config{
		Tailscale:     true,
		TailscaleHost: tailscaleHost,
	})

	httpSrv := newHTTPServer(connCtx, listenAddr, api)

	errCh := make(chan error, 1)
	go func() {
		slog.Info("convened listening",
			"listen", listenAddr,
			"db", dbPath,
			"tailscale", true,
			"idempotency_ttl", idempotencyTTL.String(),
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	exitCode := 0
	select {
	case err := <-errCh:
		if err != nil {
			slog.Error("http server error", "error", err)
			exitCode = 1
		}
	case <-ctx.Done():
		slog.Info("shutting down gracefully")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("graceful shutdown error", "error", err)
			exitCode = 1
		}
		connCancel()
	}

	stop()
	prunerWG.Wait()
	slog.Info("convened stopped")
	return exitCode
}

func newHTTPServer(baseCtx context.Context, listenAddr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout intentionally 0 so long-poll /wait up to 60s works cleanly.
	}
}

func startIdempotencyPruner(ctx context.Context, wg *sync.WaitGroup, st *store.Store, ttl, interval time.Duration) {
	pruneOnce := func() {
		if ctx.Err() != nil {
			return
		}
		cutoff := time.Now().Add(-ttl).UnixMilli()
		n, err := st.PruneIdempotencyKeys(ctx, cutoff)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("idempotency pruner failed", "error", err)
			}
			return
		}
		if n > 0 {
			slog.Info("pruned expired idempotency keys", "deleted", n, "ttl", ttl.String())
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		pruneOnce()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pruneOnce()
			}
		}
	}()
}
