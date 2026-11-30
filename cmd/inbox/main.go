// Command show-and-tell-inbox runs the ShowAndTell Inbox: a self-hosted
// backend that receives recordings from the ShowAndTell SDK.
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

	"github.com/divmora/show-and-tell-inbox/internal/blob"
	"github.com/divmora/show-and-tell-inbox/internal/config"
	"github.com/divmora/show-and-tell-inbox/internal/httpx"
	"github.com/divmora/show-and-tell-inbox/internal/ingest"
	"github.com/divmora/show-and-tell-inbox/internal/license"
	"github.com/divmora/show-and-tell-inbox/internal/server"
	"github.com/divmora/show-and-tell-inbox/internal/store"
	"github.com/divmora/show-and-tell-inbox/internal/version"
)

const usage = `show-and-tell-inbox — self-hosted backend for ShowAndTell recordings

Usage:
  show-and-tell-inbox serve     start the server (configured by INBOX_* environment variables)
  show-and-tell-inbox version   print the version

See README.md for configuration.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		if err := serve(log); err != nil {
			log.Error("fatal", "err", err)
			os.Exit(1)
		}
	case "version", "--version", "-v":
		fmt.Println(version.Version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
}

func serve(log *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lic := license.Default()
	if cfg.LicenseKey != "" {
		if err := lic.Install(cfg.LicenseKey, "env"); err != nil {
			lic.Fail("env", err)
			log.Warn("licence key rejected; running the free tier", "err", err)
		}
	}
	st := lic.Status()
	log.Info("licence", "state", st.State, "plan", st.Plan, "projects", st.Limits.Projects, "users", st.Limits.Users, "retention_days", st.Limits.RetentionDays)

	var db store.Store
	if cfg.DatabaseURL != "" {
		pg, err := store.OpenPostgres(ctx, cfg.DatabaseURL)
		if err != nil {
			return err
		}
		db = pg
	} else {
		log.Warn("INBOX_DATABASE_URL is not set: using the in-memory store, which loses metadata on restart")
		db = store.NewMemory()
	}
	defer db.Close()

	blobs, err := blob.NewLocal(cfg.DataDir)
	if err != nil {
		return err
	}
	if cfg.SecretGenerated {
		log.Warn("INBOX_SECRET is not set: generated one; presigned upload URLs stop working after a restart")
	}
	if cfg.AdminToken == "" {
		log.Warn("INBOX_ADMIN_TOKEN is not set: the admin API is disabled")
	}

	srv := &server.Server{
		Store:         db,
		Blobs:         blobs,
		License:       lic,
		AdminToken:    cfg.AdminToken,
		RetentionDays: cfg.RetentionDays,
		Log:           log,
		Ingest: &ingest.Handler{
			Store:          db,
			Blobs:          blobs,
			License:        lic,
			Secret:         cfg.Secret,
			TicketTTL:      cfg.TicketTTL,
			MaxUploadBytes: cfg.MaxUploadBytes,
			PublicURL:      cfg.PublicURL,
			Limiter:        httpx.NewRateLimiter(cfg.IngestRatePerMinute, time.Minute),
			Log:            log,
		},
	}
	go srv.RunRetention(ctx, time.Hour)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "version", version.Version)
		errc <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutdownCtx)
	}
	return nil
}
