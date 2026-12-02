package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/zwpaper/convene/internal/httpapi"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

type tsnetConfig struct {
	Hostname      string
	Dir           string
	ControlURL    string
	AuthKey       string
	HTTPS         bool
	Port          int
	Ephemeral     bool
	Verbose       bool
	DBPath        string
	PruneTTL      string
	UIHandler     http.Handler
	WebUIEmbedded bool
}

func runTSNet(
	ctx context.Context,
	connCtx context.Context,
	connCancel context.CancelFunc,
	st *store.Store,
	svc *service.Service,
	cfg tsnetConfig,
) int {
	ts := &tsnet.Server{
		Hostname:   strings.TrimSpace(cfg.Hostname),
		Dir:        cfg.Dir,
		ControlURL: cfg.ControlURL,
		AuthKey:    cfg.AuthKey,
		Ephemeral:  cfg.Ephemeral,
	}
	if cfg.Verbose {
		ts.Logf = log.Printf
	}

	if err := ts.Start(); err != nil {
		slog.Error("tsnet start failed", "error", err)
		return 1
	}
	defer func() {
		if err := ts.Close(); err != nil {
			slog.Warn("tsnet close failed", "error", err)
		}
	}()

	lc, err := ts.LocalClient()
	if err != nil {
		slog.Error("tsnet local client failed", "error", err)
		return 1
	}

	status, err := ts.Up(ctx)
	if err != nil {
		if ctx.Err() != nil {
			slog.Info("tsnet startup canceled")
			return 0
		}
		slog.Error("tsnet up failed", "error", err)
		return 1
	}

	api := httpapi.NewServerWithUI(st, svc, identity.Config{
		WhoIs: newTSNetWhoIsFunc(lc),
	}, cfg.UIHandler)

	useHTTPS := cfg.HTTPS && status.Self != nil && status.Self.HasCap(tailcfg.CapabilityHTTPS) && len(ts.CertDomains()) > 0

	type listenerServer struct {
		ln  net.Listener
		srv *http.Server
	}
	var servers []listenerServer

	if useHTTPS {
		tlsLn, err := ts.ListenTLS("tcp", ":443")
		if err != nil {
			slog.Error("tsnet listen TLS :443 failed", "error", err)
			return 1
		}
		servers = append(servers, listenerServer{
			ln:  tlsLn,
			srv: newHTTPServer(connCtx, ":443", api),
		})

		httpLn, err := ts.Listen("tcp", ":80")
		if err != nil {
			_ = tlsLn.Close()
			slog.Error("tsnet listen :80 failed", "error", err)
			return 1
		}
		servers = append(servers, listenerServer{
			ln:  httpLn,
			srv: newHTTPServer(connCtx, ":80", newHTTPSRedirectHandler(status, ts.CertDomains())),
		})
	} else {
		addr := fmt.Sprintf(":%d", cfg.Port)
		httpLn, err := ts.Listen("tcp", addr)
		if err != nil {
			slog.Error("tsnet listen failed", "addr", addr, "error", err)
			return 1
		}
		servers = append(servers, listenerServer{
			ln:  httpLn,
			srv: newHTTPServer(connCtx, addr, api),
		})
	}

	logTSNetReady(status, ts, cfg, useHTTPS)

	errCh := make(chan error, len(servers))
	for _, ls := range servers {
		go func(ls listenerServer) {
			if err := ls.srv.Serve(ls.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}(ls)
	}

	exitCode := 0
	select {
	case err := <-errCh:
		slog.Error("tsnet http server error", "error", err)
		exitCode = 1
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
		defer cancel()
		for _, ls := range servers {
			if sErr := ls.srv.Shutdown(shutdownCtx); sErr != nil {
				slog.Warn("tsnet shutdown error", "error", sErr)
			}
		}
		connCancel()
	case <-ctx.Done():
		slog.Info("shutting down gracefully")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
		defer cancel()
		for _, ls := range servers {
			if err := ls.srv.Shutdown(shutdownCtx); err != nil {
				slog.Error("graceful shutdown error", "error", err)
				exitCode = 1
			}
		}
		connCancel()
	}

	return exitCode
}

func newTSNetWhoIsFunc(lc *local.Client) identity.WhoIsFunc {
	return func(ctx context.Context, remoteAddr string) (*identity.WhoIsIdentity, error) {
		who, err := lc.WhoIs(ctx, remoteAddr)
		if err != nil {
			return nil, err
		}
		if who == nil || who.Node == nil || who.UserProfile == nil {
			return nil, errors.New("incomplete whois response")
		}
		return &identity.WhoIsIdentity{
			LoginName:     who.UserProfile.LoginName,
			DisplayName:   who.UserProfile.DisplayName,
			ProfilePicURL: who.UserProfile.ProfilePicURL,
			IsTagged:      who.Node.IsTagged(),
		}, nil
	}
}

func newHTTPSRedirectHandler(status *ipnstate.Status, certDomains []string) http.Handler {
	var fallbackHost string
	if status != nil && status.Self != nil {
		fallbackHost = strings.TrimSuffix(status.Self.DNSName, ".")
	}
	if fallbackHost == "" && len(certDomains) > 0 {
		fallbackHost = certDomains[0]
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.TrimSpace(r.Host)
		if h, p, err := net.SplitHostPort(host); err == nil && p == "80" {
			if strings.Contains(h, ":") {
				host = "[" + h + "]"
			} else {
				host = h
			}
		}
		if host == "" {
			host = fallbackHost
		}
		target := "https://" + host + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

func logTSNetReady(status *ipnstate.Status, ts *tsnet.Server, cfg tsnetConfig, useHTTPS bool) {
	var fqdn string
	if status != nil && status.Self != nil {
		fqdn = strings.TrimSuffix(status.Self.DNSName, ".")
	}
	if fqdn == "" && len(ts.CertDomains()) > 0 {
		fqdn = ts.CertDomains()[0]
	}

	ip4, ip6 := ts.TailscaleIPs()
	var ips []string
	if ip4.IsValid() {
		ips = append(ips, ip4.String())
	}
	if ip6.IsValid() {
		ips = append(ips, ip6.String())
	}

	var urls []string
	if useHTTPS {
		if fqdn != "" {
			urls = append(urls, "https://"+fqdn)
		}
		slog.Info("convened tsnet listening",
			"fqdn", fqdn,
			"tailscale_ips", ips,
			"https_port", 443,
			"http_redirect_port", 80,
			"urls", urls,
			"db", cfg.DBPath,
			"webui_embedded", cfg.WebUIEmbedded,
			"idempotency_ttl", cfg.PruneTTL,
		)
		return
	}

	portSuffix := ""
	if cfg.Port != 80 {
		portSuffix = fmt.Sprintf(":%d", cfg.Port)
	}
	if fqdn != "" {
		urls = append(urls, "http://"+fqdn+portSuffix)
	}
	if ip4.IsValid() {
		urls = append(urls, "http://"+ip4.String()+portSuffix)
	}
	slog.Info("convened tsnet listening",
		"fqdn", fqdn,
		"tailscale_ips", ips,
		"http_port", cfg.Port,
		"urls", urls,
		"db", cfg.DBPath,
		"webui_embedded", cfg.WebUIEmbedded,
		"idempotency_ttl", cfg.PruneTTL,
	)
}
