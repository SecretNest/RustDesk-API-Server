// Command rustdesk-api-server serves the RustDesk client API over plain HTTP.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/SecretNest/RustDesk-API-Server/internal/config"
	"github.com/SecretNest/RustDesk-API-Server/internal/server"
	"github.com/SecretNest/RustDesk-API-Server/internal/store"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		log.Error("invalid configuration", "err", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(cfg.Listen))
	}
	if err := run(cfg, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(cfg config.Config, log *slog.Logger) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	// The image starts as root only so that it can adopt whatever owns the data
	// directory. Nothing below this line runs as root.
	if err := dropPrivileges(cfg.DataDir, log); err != nil {
		return fmt.Errorf("drop root privileges: %w (when started as root the container needs the CHOWN, SETUID, and SETGID capabilities; alternatively start it with --user <uid>:<gid>)", err)
	}
	if err := checkWritable(cfg.DataDir); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "rustdesk-api-server.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := server.Bootstrap(ctx, st, cfg.AdminUsername, cfg.AdminPassword, log); err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.New(server.Options{Store: st, MaxPeersPerAB: cfg.MaxPeersPerAB, Logger: log}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Listen, "version", version)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// healthcheck asks the running server for a cheap endpoint; the exit code is the result.
// The runtime image has no shell or curl, so the binary checks itself.
func healthcheck(listen string) int {
	url, err := healthURL(listen)
	if err != nil {
		return 1
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// healthURL returns the URL to probe for a server listening on listen. A wildcard
// address is reached through loopback; a specific address is probed as given, since a
// server bound to one address does not answer on another.
func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/api/login-options", nil
}
