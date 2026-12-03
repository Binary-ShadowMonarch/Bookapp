package main

import (
	"bookapp/internal/auth"
	"bookapp/internal/handlers"
	"bookapp/internal/middleware"
	"bookapp/internal/migrate"
	"bookapp/internal/store"
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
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
	dsn := os.Getenv("DATABASE_URL")
	pgStore, err := store.NewPostgresStore(dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}

	// Run migrations on startup
	if err := runMigrationsOnStartup(dsn); err != nil {
		slog.Error("failed to run migrations", "error", err)
		os.Exit(1)
	}

	authSvc := auth.NewService(pgStore)

	// 2) wire up handlers
	router := handlers.NewRouter(authSvc)

	// Wrap router with request ID and access log middleware
	router = middleware.RequestID(router)
	router = middleware.AccessLog(router)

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

	slog.Info("backend server listening", "addr", srv.Addr)

	// Graceful shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()
		slog.Info("shutting down...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("server shutdown error", "error", err)
		}
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			slog.Error("metrics server shutdown error", "error", err)
		}
	}()

	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server error", "error", err)
		os.Exit(1)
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

func runMigrations() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		slog.Error("DATABASE_URL not set")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := migrate.RunMigrations(db); err != nil {
		slog.Error("migration failed", "error", err)
		os.Exit(1)
	}
	slog.Info("migrations completed")
}

func showMigrationStatus() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		slog.Error("DATABASE_URL not set")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	version, dirty, err := migrate.MigrationStatus(db)
	if err != nil {
		slog.Error("failed to get migration status", "error", err)
		os.Exit(1)
	}
	slog.Info("migration status", "version", version, "dirty", dirty)
}

func listMigrations() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		slog.Error("DATABASE_URL not set")
		os.Exit(1)
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		slog.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	migrations, err := migrate.ListMigrations(db)
	if err != nil {
		slog.Error("failed to list migrations", "error", err)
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
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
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
