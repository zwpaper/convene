package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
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
	"github.com/zwpaper/convene/internal/webui"
)

const (
	defaultIdempotencyTTL    = 168 * time.Hour // 7 days
	idempotencyPruneInterval = 1 * time.Hour
	gracefulShutdownTimeout  = 10 * time.Second
)

func runServe(opts *cliOptions, args []string, _ io.Writer, stderr io.Writer) int {
	var (
		listenAddr     string
		noUI           bool
		idempotencyTTL time.Duration
	)

	fs := newSubFlagSet("serve", opts, stderr)
	fs.StringVar(&listenAddr, "listen", "127.0.0.1:8080", "HTTP listen address")
	fs.BoolVar(&noUI, "no-ui", false, "Disable serving the embedded Web UI")
	fs.DurationVar(&idempotencyTTL, "idempotency-ttl", defaultIdempotencyTTL, "Retention TTL for idempotency keys (0 disables pruning)")
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}

	if idempotencyTTL < 0 {
		fmt.Fprintln(stderr, "error: --idempotency-ttl must be >= 0")
		return 2
	}

	dbPath, err := resolveDBPath(opts.db, opts.cwd)
	if err != nil {
		slog.Error("resolve database path failed", "error", err)
		return 1
	}

	if !isLoopbackListenAddr(listenAddr) {
		slog.Warn("convene serve is binding to a non-loopback address without authentication",
			"listen", listenAddr,
		)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	connCtx, connCancel := context.WithCancel(context.Background())
	defer connCancel()

	st, err := openStoreAndMigrate(ctx, dbPath)
	if err != nil {
		slog.Error("open store failed", "db", dbPath, "error", err)
		return 1
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Warn("close store failed", "error", err)
		}
	}()

	var prunerWG sync.WaitGroup
	if idempotencyTTL > 0 {
		startIdempotencyPruner(ctx, &prunerWG, st, idempotencyTTL, idempotencyPruneInterval)
	} else {
		slog.Info("idempotency key pruner disabled", "idempotency_ttl", idempotencyTTL.String())
	}

	brk := broker.New()
	svc := service.NewWithShutdown(st, brk, ctx.Done())
	uiHandler, webuiEmbedded := resolveWebUI(noUI)

	api := httpapi.NewServerWithUI(st, svc, identity.Config{
		DefaultActor: opts.actor,
	}, uiHandler)

	httpSrv := newHTTPServer(connCtx, listenAddr, api)

	errCh := make(chan error, 1)
	go func() {
		slog.Info("convene listening",
			"listen", listenAddr,
			"db", dbPath,
			"webui_embedded", webuiEmbedded,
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
	slog.Info("convene stopped")
	return exitCode
}

func resolveWebUI(noUI bool) (http.Handler, bool) {
	if noUI {
		return nil, false
	}
	return webui.Handler()
}

func isLoopbackListenAddr(listenAddr string) bool {
	host := strings.TrimSpace(listenAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else {
		host = strings.TrimPrefix(host, "[")
		host = strings.TrimSuffix(host, "]")
	}
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newHTTPServer(baseCtx context.Context, listenAddr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      65 * time.Second,
		IdleTimeout:       120 * time.Second,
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
