package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kawaleshreyas86/clearledger/internal/config"
)

func main() {
	if err := run(); err != nil {
		slog.Error("clearledger api exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	slog.SetDefault(logger)

	// Phase 1 uses Go's stdlib ServeMux for /healthz.
	// In Phase 3 we introduce go-chi/chi for REST routes and middleware chains.
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           newHandler(),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}

	// Listen for SIGINT (Ctrl+C locally) and SIGTERM (Kubernetes pod termination).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Start the HTTP server in a goroutine so main can wait on OS signals.
	serverErrCh := make(chan error, 1)
	go func() {
		logger.Info("starting clearledger api server",
			"addr", cfg.HTTPAddr,
			"shutdown_timeout", cfg.ShutdownTimeout.String(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
		close(serverErrCh)
	}()

	select {
	case err := <-serverErrCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received; draining in-flight HTTP requests",
			"timeout", cfg.ShutdownTimeout.String(),
		)
	}

	// Use a fresh context with timeout because the signal context is already cancelled.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	start := time.Now()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}

	logger.Info("clearledger api server stopped cleanly",
		"drain_duration_ms", time.Since(start).Milliseconds(),
	)
	return nil
}

func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"service": "clearledger-api",
		})
	})
	return mux
}
