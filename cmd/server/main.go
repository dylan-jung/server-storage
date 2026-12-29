// Command server runs the storage service. This file is the composition
// root: the only place that knows which adapter fulfils which port.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dylan-jung/cabinet/internal/adapter/blob/cloud"
	"github.com/dylan-jung/cabinet/internal/adapter/blob/local"
	"github.com/dylan-jung/cabinet/internal/adapter/crypto"
	"github.com/dylan-jung/cabinet/internal/adapter/httpapi"
	"github.com/dylan-jung/cabinet/internal/adapter/oidc"
	"github.com/dylan-jung/cabinet/internal/adapter/sqlite"
	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/infra/config"
	"github.com/dylan-jung/cabinet/internal/usecase"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
	"github.com/dylan-jung/cabinet/web"
)

// version is the released version, set when the image is built.
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

type app struct {
	auth        *usecase.Auth
	library     *usecase.Library
	shares      *usecase.Shares
	tokens      *usecase.Tokens
	artifacts   *usecase.Artifacts
	uploads     *usecase.Uploads
	connections *usecase.Connections
	connect     *usecase.Connect
	signIn      port.SignIn
	close       func()
}

func compose(ctx context.Context, cfg config.Config) (*app, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return nil, err
	}
	db, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	var blobs port.BlobStore
	closeBlobs := func() {}
	if cfg.StorageURL == "" {
		blobs, err = local.New(filepath.Join(cfg.DataDir, "blobs"))
	} else {
		var c *cloud.Store
		if c, err = cloud.Open(ctx, cfg.StorageURL); err == nil {
			blobs, closeBlobs = c, func() { c.Close() }
		}
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open storage: %w", err)
	}

	var (
		secrets = crypto.Secrets{}
		clock   = crypto.SystemClock{}
		hasher  = crypto.Argon2{}
	)
	a := &app{
		auth: &usecase.Auth{
			Users: db.Users(), Sessions: db.Sessions(),
			Hasher: hasher, Secrets: secrets, Clock: clock,
			OwnerEmail: cfg.SSOOwnerEmail,
		},
		library: &usecase.Library{
			Nodes: db.Nodes(), Blobs: blobs, Shares: db.Shares(), Secrets: secrets, Clock: clock,
			Refs:           db.Artifacts(),
			Connections:    db.Connections(),
			MaxUploadBytes: cfg.MaxUploadBytes,
			QuotaBytes:     cfg.QuotaBytes,
		},
		shares: &usecase.Shares{
			Shares: db.Shares(), Nodes: db.Nodes(), Sessions: db.Sessions(),
			Hasher: hasher, Secrets: secrets, Clock: clock,
		},
		tokens: &usecase.Tokens{Tokens: db.Tokens(), Secrets: secrets, Clock: clock},
		close:  func() { closeBlobs(); db.Close() },
	}
	a.artifacts = &usecase.Artifacts{
		Library: a.library, Artifacts: db.Artifacts(), Refs: db.Artifacts(), Connections: db.Connections(),
		Blobs: blobs, Secrets: secrets, Clock: clock,
	}
	a.uploads = &usecase.Uploads{Library: a.library, Artifacts: a.artifacts, Tickets: db.Tickets(), Secrets: secrets, Clock: clock}
	a.connections = &usecase.Connections{
		Library: a.library, Connections: db.Connections(), Artifacts: db.Artifacts(), Nodes: db.Nodes(),
		Tokens: a.tokens, Secrets: secrets, Clock: clock,
	}
	if cfg.SSOIssuer != "" {
		a.signIn = oidc.New(cfg.SSOIssuer, cfg.SSOClientID)
	}
	a.connect = &usecase.Connect{Requests: db.ConnectRequests(), Connections: a.connections, Secrets: secrets, Clock: clock}
	return a, nil
}

// api wires every use case into the HTTP adapter. The tests serve through
// this same function, so a use case left out here fails them.
func (a *app) api(log *slog.Logger) *httpapi.Server {
	srv := &httpapi.Server{
		Auth: a.auth, Library: a.library, Shares: a.shares, Tokens: a.tokens,
		Artifacts: a.artifacts, Uploads: a.uploads, Connections: a.connections, Connect: a.connect, Log: log, Version: version,
		SignIn: a.signIn,
	}
	return srv
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	a, err := compose(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.close()

	if len(os.Args) > 1 {
		return command(ctx, log, a, os.Args[1:])
	}

	if cfg.SSOIssuer == "" && cfg.AdminUsername != "" && cfg.AdminPassword != "" {
		did, err := a.auth.Provision(ctx, cfg.AdminUsername, cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("admin account: %w", err)
		}
		if did != "" {
			log.Info("admin account "+did, "username", cfg.AdminUsername)
		}
	}

	if cfg.TrashRetention > 0 {
		go housekeeping(ctx, log, a.library, a.uploads, a.artifacts, cfg.TrashRetention)
	}

	api := a.api(log)
	api.Static, api.TrustProxy = web.Dist(), cfg.TrustProxy
	if api.Static == nil {
		log.Warn("web app is not built in; serving the API only")
	}
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// No read/write timeouts: uploads and downloads may run for hours.
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	storage := cfg.StorageURL
	if storage == "" {
		storage = "local disk"
	}
	log.Info("listening", "addr", cfg.Addr, "data", cfg.DataDir, "storage", storage)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// housekeeping permanently deletes what has outstayed the trash retention.
func housekeeping(ctx context.Context, log *slog.Logger, lib *usecase.Library, uploads *usecase.Uploads, artifacts *usecase.Artifacts, keep time.Duration) {
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		if n, err := uploads.Sweep(ctx); err != nil {
			log.Error("upload cleanup failed", "err", err)
		} else if n > 0 {
			log.Info("abandoned uploads moved to the trash", "count", n)
		}
		// Before the trash is emptied, so what goes today is recoverable
		// for as long as anything in the trash is.
		if n, err := artifacts.Expire(ctx, time.Now()); err != nil {
			log.Error("artifact keeping failed", "err", err)
		} else if n > 0 {
			log.Info("artifacts past their keeping deleted", "count", n)
		}
		if n, err := lib.PurgeExpired(ctx, keep); err != nil {
			log.Error("trash cleanup failed", "err", err)
		} else if n > 0 {
			log.Info("trash cleanup", "removed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// command runs a one-off maintenance task instead of the server:
//
//	server import <dir>   copy a directory tree into the library root
func command(ctx context.Context, log *slog.Logger, a *app, args []string) error {
	switch {
	case args[0] == "import" && len(args) == 2:
		return importDir(ctx, log, a.library, args[1])
	}
	return fmt.Errorf("usage: server [import <dir>]")
}

// importDir copies files from disk into the library, keeping the folder
// structure. Existing names are kept and the newcomer gets a numbered name.
// Symbolic links are skipped: following one could pull in anything.
func importDir(ctx context.Context, log *slog.Logger, lib *usecase.Library, dir string) error {
	admin := domain.Principal{Kind: domain.PrincipalAdmin, UserID: "import"}
	folders := map[string]domain.NodeID{".": domain.RootID}
	files := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		parent := folders[filepath.Dir(rel)]
		switch {
		case d.IsDir():
			n, err := lib.CreateFolder(ctx, admin, parent, d.Name())
			if errors.Is(err, domain.ErrConflict) {
				existing, derr := lib.Describe(ctx, admin, parent)
				if derr != nil {
					return derr
				}
				for _, c := range existing.Children {
					if c.Node.Name.String() == d.Name() && c.Node.IsFolder() {
						n, err = c.Node, nil
					}
				}
			}
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			folders[rel] = n.ID
		case d.Type().IsRegular():
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = lib.Upload(ctx, admin, usecase.UploadInput{
				Parent: parent, Name: d.Name(), Content: f, OnConflict: usecase.ConflictRename,
			})
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			files++
		default:
			log.Warn("skipped (not a regular file)", "path", rel)
		}
		return nil
	})
	log.Info("import finished", "files", files)
	return err
}
