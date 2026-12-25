package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jdelic/artifactsd/internal/audit"
	"github.com/jdelic/artifactsd/internal/blob"
	"github.com/jdelic/artifactsd/internal/config"
	"github.com/jdelic/artifactsd/internal/server"
	"github.com/jdelic/artifactsd/internal/store"
)

// runServe opens storage, applies pending migrations (when auto-migrate is on),
// and runs the HTTP server until SIGINT/SIGTERM (or cancellation of parent)
// triggers graceful shutdown.
//
// A shutdown request that arrives while the server is still starting is a
// clean shutdown too: the startup step it interrupts fails with
// context.Canceled, which is reported as nil rather than as an error
// (artifactsd-6zw). Migrations and deferred maintenance run to completion
// regardless (they use context.WithoutCancel).
func runServe(parent context.Context, cfg *config.Config, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(parent, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err := startAndServe(ctx, cfg, stderr)
	if err != nil && ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// startAndServe is runServe's body; ctx is the shutdown-signal context.
func startAndServe(ctx context.Context, cfg *config.Config, stderr io.Writer) error {
	printBanner(stderr, cfg)
	log := audit.NewAppLogger(stderr, cfg.Server.LogLevel, audit.LogFullURLs(cfg.Server.LogFullURLs))
	access := audit.NewAccessLogger(os.Stdout).WithFullURLs(cfg.Server.LogFullURLs)
	if cfg.Server.LogFullURLs {
		log.Warn("full URL logging is on: the logs contain working share and upload links")
	}

	db, err := store.OpenInDir(ctx, cfg.Server.DataDir)
	if err != nil {
		return err
	}
	// Ownership of db passes to the server, which closes it on shutdown.

	if cfg.Server.AutoMigrate {
		version, merr := db.Migrate(context.WithoutCancel(ctx))
		if merr != nil {
			_ = db.Close()
			return merr
		}
		log.Info("migrations applied", "schema_version", version)
	}

	st := store.New(db).WithDefaultDeleteAfterCreation(cfg.Policy.DeleteAfterCreation).
		WithMaxFilesPerCollection(cfg.Limits.MaxFilesPerCollection)
	// Deferred post-migration work (e.g. recomputing expires_at after a change
	// to how it is derived) must finish before the janitor's first pass. Like
	// Migrate above it runs to completion even if a shutdown signal arrives
	// meanwhile: it is the tail of a migration, and a signal during startup is
	// a clean shutdown, not an error.
	rep, err := st.RunPendingMaintenance(context.WithoutCancel(ctx), string(cfg.Policy.Visibility))
	if err != nil {
		_ = db.Close()
		return err
	}
	logMaintenance(log, rep)
	if err := seedBootstrapToken(ctx, st, cfg.Bootstrap.Token, log); err != nil {
		_ = db.Close()
		return err
	}

	blobStore, err := blob.NewFSStore(cfg.Server.DataDir)
	if err != nil {
		_ = db.Close()
		return err
	}

	srv := server.New(server.Options{
		Config: cfg,
		Logger: log,
		Access: access,
		DB:     db,
		Store:  st,
		Blob:   blobStore,
	})
	return srv.Run(ctx)
}

// logMaintenance reports one-time repairs made after a migration.
func logMaintenance(log *slog.Logger, rep *store.MaintenanceReport) {
	for _, f := range rep.MovedFiles {
		log.Info("repaired a file path that could not be opened", "collection", f.Collection, "from", f.From, "to", f.To)
	}
	if rep.RepairedLinks > 0 {
		log.Info("normalized the target folder of upload links", "links", rep.RepairedLinks)
	}
	if rep.Recomputed > 0 {
		log.Info("recomputed denormalized columns", "rows", rep.Recomputed)
	}
}
