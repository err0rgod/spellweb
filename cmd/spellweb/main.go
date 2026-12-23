// Command spellweb runs the spellweb HTTP server: the public web app and JSON
// API, the token-authenticated cast proxy, and admin endpoints.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"spellweb/internal/server"
)

// version is the server version string. Release builds override it with
// -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "spellweb: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("spellweb " + version)
		return nil
	}
	logger := log.New(os.Stderr, "spellweb ", log.LstdFlags|log.LUTC)
	logger.SetOutput(os.Stderr)

	cfg, err := server.LoadConfig()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	if cfg.AdminToken == "" {
		logger.Printf("SPELLWEB_ADMIN_TOKEN is not set; admin routes are disabled")
	}
	if cfg.ProviderKey == "" {
		logger.Printf("TOKENHARBOR_API_KEY is not set; cast is disabled")
	}
	if cfg.WebCast && cfg.ProviderKey == "" {
		logger.Printf("SPELLWEB_WEB_CAST is set but no provider key is configured; web cast stays disabled")
	}

	srv, err := server.New(cfg, server.Options{Logger: logger})
	if err != nil {
		return err
	}
	defer srv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Ensure packs before accepting traffic. A missing spell binary or a
	// failed setup is logged and the server still starts; data routes return
	// a 503 JSON error until spell is available.
	ensureCtx, ensureCancel := context.WithTimeout(ctx, 2*time.Minute)
	if err := srv.EnsurePacks(ensureCtx); err != nil {
		logger.Printf("warning: %v", err)
	}
	ensureCancel()

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Addr, err)
	}
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          logger,
	}
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(ln)
	}()
	logger.Printf("spellweb listening on http://%s (data dir %s, spell binary %s)", ln.Addr().String(), cfg.DataDir, cfg.SpellBin)

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	logger.Printf("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	logger.Printf("stopped")
	return nil
}
