package main

import (
	"bookapp/internal/auth"
	"bookapp/internal/handlers"
	"bookapp/internal/maintenance"
	"bookapp/internal/metrics"
	"bookapp/internal/middleware"
	"bookapp/internal/migrate"
	"bookapp/internal/store"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	_ = godotenv.Load(".env")
	_ = godotenv.Load()

	// Handle migration subcommands
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "migrate":
			runMigrations()
			return
		case "migrate-status":
			showMigrationStatus()
			return
		case "migrate-list":
			listMigrations()
			return
		case "-healthcheck":
			healthcheck()
			return
		}
	}

	// Configure slog
	logLevel := slog.LevelInfo
	if lvl := os.Getenv("LOG_LEVEL"); lvl != "" {
		var level slog.Level
		if err := level.UnmarshalText([]byte(lvl)); err == nil {
			logLevel = level
		}
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: logLevel,
	}))
	slog.SetDefault(logger)

	// load DSN from ENV
	dsn := databaseDSN()
	pgStore, err := store.NewPostgresStore(dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}

	// Run migrations on startup
	if err := runMigrationsOnStartup(dsn); err != nil {
		slog.Error("failed to run migrations", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}

	authSvc := auth.NewService(pgStore)

	// 2) wire up handlers
	router := handlers.NewRouter(authSvc)

	// Wrap router with request ID and access log middleware.
	// RequestID must be outermost so AccessLog sees the ID in the request context.
	router = middleware.AccessLog(router)
	router = middleware.RequestID(router)

	// 3) start server
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Metrics server (internal, not exposed via nginx)
	metricsSrv := &http.Server{
		Addr:    ":9090",
		Handler: promhttp.Handler(),
	}

	// Start metrics server
	go func() {
		slog.Info("metrics server listening", "addr", metricsSrv.Addr)
		if err := metricsSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("metrics server error", "error", err)
		}
	}()

	// Graceful shutdown: docker stop sends SIGTERM, so listen for both.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Hourly cleanup of expired refresh tokens and email verifications.
	// It shares the shutdown context so a signal stops it before the DB closes.
	backgroundCtx, cancelBackground := context.WithCancel(ctx)
	defer cancelBackground()
	var backgroundWG sync.WaitGroup
	backgroundWG.Add(1)
	go func() {
		defer backgroundWG.Done()
		maintenance.Run(backgroundCtx, time.Hour, pgStore, func(refreshTokens, emailVerifications int64, err error) {
			if err != nil {
				slog.Warn("expired row cleanup failed", "error", redactSecrets(err.Error()))
				return
			}
			metrics.CleanupDeletedTotal.WithLabelValues(metrics.TableRefreshTokens).Add(float64(refreshTokens))
			metrics.CleanupDeletedTotal.WithLabelValues(metrics.TableEmailVerifications).Add(float64(emailVerifications))
			slog.Info("expired rows cleaned",
				"refresh_tokens", refreshTokens,
				"email_verifications", emailVerifications)
		})
	}()

	slog.Info("backend server listening", "addr", srv.Addr)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		// Server stopped on its own (for example, the port was unavailable).
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server error", "error", err)
			_ = pgStore.Close()
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	const shutdownGrace = 30 * time.Second
	slog.Info("shutting down", "grace", shutdownGrace.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()

	// Stop accepting connections and wait for in-flight requests (including
	// slow book downloads) before closing the database below them.
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("server shutdown error", "error", err)
	}
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		slog.Error("metrics server shutdown error", "error", err)
	}
	// Stop the cleanup loop and wait for it to leave the DB before closing.
	cancelBackground()
	backgroundWG.Wait()
	if err := pgStore.Close(); err != nil {
		slog.Error("database close error", "error", err)
	}
	slog.Info("server stopped")
}

func runMigrationsOnStartup(dsn string) error {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	return migrate.RunMigrations(db)
}

// databaseDSN returns DATABASE_URL when set. Otherwise it returns an empty
// connection string so lib/pq reads PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE/
// PGSSLMODE directly. That avoids embedding a password in a URL, where
// reserved characters (%, @, /, #, ...) would corrupt or change the value.
func databaseDSN() string {
	return os.Getenv("DATABASE_URL")
}

func databaseConfigured() bool {
	return os.Getenv("DATABASE_URL") != "" || os.Getenv("PGHOST") != "" || os.Getenv("PGDATABASE") != ""
}

// redactSecrets keeps startup errors loggable: driver errors can echo the DSN.
func redactSecrets(msg string) string {
	for _, key := range []string{"DATABASE_URL", "PGPASSWORD"} {
		if v := os.Getenv(key); len(v) >= 4 {
			msg = strings.ReplaceAll(msg, v, "[REDACTED]")
		}
	}
	return msg
}

func runMigrations() {
	dsn := databaseDSN()
	if !databaseConfigured() {
		slog.Error("database not configured (set DATABASE_URL or PGHOST/PGDATABASE)")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	if err := migrate.RunMigrations(db); err != nil {
		slog.Error("migration failed", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}
	slog.Info("migrations completed")
}

func showMigrationStatus() {
	dsn := databaseDSN()
	if !databaseConfigured() {
		slog.Error("database not configured (set DATABASE_URL or PGHOST/PGDATABASE)")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	version, dirty, err := migrate.MigrationStatus(db)
	if err != nil {
		slog.Error("failed to get migration status", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}
	slog.Info("migration status", "version", version, "dirty", dirty)
}

func listMigrations() {
	dsn := databaseDSN()
	if !databaseConfigured() {
		slog.Error("database not configured (set DATABASE_URL or PGHOST/PGDATABASE)")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}
	defer db.Close()

	migrations, err := migrate.ListMigrations(db)
	if err != nil {
		slog.Error("failed to list migrations", "error", redactSecrets(err.Error()))
		os.Exit(1)
	}

	for _, m := range migrations {
		status := "pending"
		if m.Applied {
			status = "applied"
		}
		if m.Dirty {
			status = "DIRTY"
		}
		slog.Info("migration", "version", m.Version, "name", m.Name, "status", status)
	}
}

func healthcheck() {
	dsn := databaseDSN()
	if !databaseConfigured() {
		os.Exit(1)
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		os.Exit(1)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
