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
	"github.com/kawaleshreyas86/clearledger/internal/db"
)

// Pinger is a narrow interface satisfied by *pgxpool.Pool (and test fakes).
// Defining small interfaces at the consumer site is a core Go idiom that keeps
// HTTP handlers easy to unit-test without spinning up a database for every test.
type Pinger interface {
	Ping(ctx context.Context) error
}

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

	// Listen for SIGINT (Ctrl+C locally) and SIGTERM (Kubernetes pod termination).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Connect PostgreSQL connection pool before accepting traffic.
	pool, err := db.NewPool(ctx, db.PoolOptions{
		DatabaseURL: cfg.DatabaseURL,
		MaxConns:    cfg.DBMaxConns,
		MinConns:    cfg.DBMinConns,
	})
	if err != nil {
		return err
	}
	// Deferred AFTER we finish draining HTTP requests so in-flight transfers
	// never hit a closed database pool during shutdown.
	defer pool.Close()

	logger.Info("connected to postgresql",
		"max_conns", cfg.DBMaxConns,
		"min_conns", cfg.DBMinConns,
	)

	// Phase 1-2 uses Go's stdlib ServeMux for /healthz and /readyz.
	// In Phase 3 we introduce go-chi/chi for REST routes and middleware chains.
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           newHandler(pool),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
	}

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

func newHandler(dbPinger Pinger) http.Handler {
	mux := http.NewServeMux()

	// Liveness probe: strictly checks that the Go process is alive and responsive.
	// Never query external dependencies here, or a brief DB blip triggers cascading K8s restarts.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "clearledger-api",
		})
	})

	// Readiness probe: verifies backing dependencies (Postgres now; +Redis in Phase 7)
	// so Kubernetes stops routing traffic to this pod if dependencies are unreachable.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := dbPinger.Ping(pingCtx); err != nil {
			slog.WarnContext(r.Context(), "readiness check failed", "dependency", "postgres", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status": "not_ready",
				"checks": map[string]string{
					"postgres": "unavailable",
				},
			})
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ready",
			"checks": map[string]string{
				"postgres": "ok",
			},
		})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
