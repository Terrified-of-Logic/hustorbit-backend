package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/config"
	"hustorbit-backend/internal/server"
	"hustorbit-backend/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("hustorbit stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	args := os.Args[1:]
	if len(args) != 0 && args[0] != "import-competitions" && args[0] != "import-academic" &&
		(len(args) != 2 || args[0] != "create-user") {
		return errors.New("usage: hustorbit-backend [create-user <nickname> | import-competitions [flags] <directory> | import-academic [flags] <file>]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) != 0 && args[0] == "import-competitions" {
		return importCompetitions(ctx, cfg.DatabasePath, args[1:])
	}
	if len(args) != 0 && args[0] == "import-academic" {
		return importAcademic(ctx, cfg.DatabasePath, args[1:])
	}

	startupCtx, cancelStartup := context.WithTimeout(ctx, 15*time.Second)
	database, err := store.Open(startupCtx, cfg.DatabasePath)
	cancelStartup()
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer database.Close()

	if len(args) != 0 {
		return createUser(ctx, database, args[1])
	}

	if cfg.Env != "development" {
		gin.SetMode(gin.ReleaseMode)
	}
	srv, err := server.New(cfg, logger, database)
	if err != nil {
		return err
	}
	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		srv.RunProfileExtraction(workerCtx)
	}()
	defer func() {
		cancelWorker()
		<-workerDone
	}()

	// Buffered so the goroutine never blocks if run returns early.
	errCh := make(chan error, 1)
	go func() {
		logger.Info("server listening", "addr", srv.Addr, "env", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownPeriod)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	return <-errCh
}
