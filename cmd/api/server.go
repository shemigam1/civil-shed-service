package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"os"
)

const (
	defaultIdleTimeout = time.Minute
	// Headers must arrive quickly; the whole request (headers + body) gets
	// longer so slow mobile connections aren't cut off mid-body.
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 15 * time.Second
	defaultWriteTimeout      = 10 * time.Second

	// defaultShutdownPeriod caps how long in-flight requests get to finish
	// after SIGINT/SIGTERM before the server stops anyway.
	defaultShutdownPeriod = 20 * time.Second
)

func (app *application) serveHTTP() error {
	handler, err := app.routes()
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              fmt.Sprintf(":%d", app.config.httpPort),
		Handler:           handler,
		ErrorLog:          slog.NewLogLogger(app.logger.Handler(), slog.LevelWarn),
		IdleTimeout:       defaultIdleTimeout,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      defaultWriteTimeout,
	}

	shutdownErrorChan := make(chan error)

	go func() {
		quitChan := make(chan os.Signal, 1)
		signal.Notify(quitChan, syscall.SIGINT, syscall.SIGTERM)
		s := <-quitChan

		app.logger.Info("stopping server", slog.Group("server", "addr", srv.Addr), "signal", s.String())

		ctx, cancel := context.WithTimeout(context.Background(), defaultShutdownPeriod)
		defer cancel()

		shutdownErrorChan <- srv.Shutdown(ctx)
	}()

	if tls := app.config.tls; tls.certFile != "" {
		app.logger.Info("starting server", slog.Group("server", "addr", srv.Addr, "scheme", "https"))
		err = srv.ListenAndServeTLS(tls.certFile, tls.keyFile)
	} else {
		app.logger.Info("starting server", slog.Group("server", "addr", srv.Addr, "scheme", "http"))
		err = srv.ListenAndServe()
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	err = <-shutdownErrorChan
	if err != nil {
		return err
	}

	// Stop River after HTTP (so requests can still enqueue) and before the
	// pool closes, letting running jobs finish within the shutdown period.
	app.logger.Info("stopping background jobs")
	stopCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownPeriod)
	defer cancel()
	if err := app.jobs.Stop(stopCtx); err != nil {
		return fmt.Errorf("stop jobs: %w", err)
	}

	app.logger.Info("shutdown complete")
	return nil
}
