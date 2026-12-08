// Package server wires routes and middleware into an http.Server.
package server

import (
	"log/slog"
	"net/http"
	"time"

	"hustorbit-backend/internal/config"
)

// New builds the HTTP server with all routes mounted.
func New(cfg config.Config, logger *slog.Logger) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /api/v1/ping", ping)

	return &http.Server{
		Addr:              cfg.Addr(),
		Handler:           chain(mux, recoverer(logger), requestLogger(logger)),
		ReadHeaderTimeout: cfg.ReadTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       60 * time.Second,
	}
}

// chain applies middlewares so that the first one is outermost.
func chain(h http.Handler, middlewares ...func(http.Handler) http.Handler) http.Handler {
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	return h
}
