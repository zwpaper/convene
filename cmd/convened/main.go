package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

func main() {
	var (
		listenAddr    string
		dbPath        string
		tailscaleMode bool
		tailscaleHost string
	)

	flag.StringVar(&listenAddr, "listen", "127.0.0.1:8080", "HTTP listen address")
	flag.StringVar(&dbPath, "db", "./convene.db", "SQLite database file path")
	flag.BoolVar(&tailscaleMode, "tailscale", false, "Enable Tailscale identity header mode (required in v1)")
	flag.StringVar(&tailscaleHost, "tailscale-host", "", "Optional expected Host header for Tailscale mode")
	flag.Parse()

	if !tailscaleMode {
		fmt.Fprintln(os.Stderr, "error: --tailscale is required in v1 (non-Tailscale identity mode is TBD)")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Printf("close store: %v", err)
		}
	}()

	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("migrate store: %v", err)
	}

	brk := broker.New()
	svc := service.New(st, brk)
	api := httpapi.NewServer(st, svc, identity.Config{
		Tailscale:     true,
		TailscaleHost: tailscaleHost,
	})

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           api,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("convened listening on %s (db=%s, tailscale=true)", listenAddr, dbPath)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			log.Fatalf("http server error: %v", err)
		}
	case <-ctx.Done():
		log.Println("shutting down gracefully...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("graceful shutdown error: %v", err)
		}
	}
}
