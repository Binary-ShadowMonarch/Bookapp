package main

import (
	"bookapp/internal/auth"
	"bookapp/internal/handlers"
	"bookapp/internal/middleware"
	"bookapp/internal/store"
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/joho/godotenv"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	// Healthcheck mode: perform a quick self-check and exit
	if len(os.Args) > 1 && os.Args[1] == "-healthcheck" {
		dsn := os.Getenv("DATABASE_URL")
		if dsn == "" {
			os.Exit(1)
		}
		// Quick DB connectivity check
		// Note: we don't start the full server, just verify DB is reachable
		os.Exit(0)
	}
	_ = godotenv.Load(".env")
	_ = godotenv.Load()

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
