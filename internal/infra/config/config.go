// Package config reads the server's settings from the environment.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type Config struct {
	// Addr is the listen address, e.g. ":8080".
	Addr string
	// DataDir holds the database and, with local storage, the blobs.
	DataDir string
	// DatabasePath is the SQLite file. Default: <DataDir>/storage.db
	DatabasePath string
	// StorageURL selects where file contents live. Empty means local disk
	// under <DataDir>/blobs; otherwise s3://, gs:// or azblob:// (see README).
	StorageURL string
	// AdminUsername/AdminPassword create the admin on first start, instead of
	// the setup page.
	AdminUsername string
	AdminPassword string
	// MaxUploadBytes caps one upload; 0 = no cap.
	MaxUploadBytes int64
	// QuotaBytes caps the account's total storage; 0 = no cap.
	QuotaBytes int64
	// TrashRetention is how long trashed items are kept before deletion.
	TrashRetention time.Duration
	// TrustProxy: believe X-Forwarded-* headers (set behind a reverse proxy).
	TrustProxy bool
	// SSOIssuer, when set, makes people sign in through that OpenID Connect
	// issuer instead of with a password kept here. SSOOwnerEmail names the
	// one account that owns this server.
	SSOIssuer     string
	SSOClientID   string
	SSOOwnerEmail string
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func Load() (Config, error) {
	c := Config{
		Addr:          env("ADDR", ":8080"),
		DataDir:       env("DATA_DIR", "./data"),
		StorageURL:    os.Getenv("STORAGE_URL"),
		AdminUsername: os.Getenv("ADMIN_USERNAME"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
	}
	c.SSOIssuer, c.SSOClientID, c.SSOOwnerEmail = os.Getenv("SSO_ISSUER"), env("SSO_CLIENT_ID", "cabinet"), os.Getenv("SSO_OWNER_EMAIL")
	if (c.SSOIssuer == "") != (c.SSOOwnerEmail == "") {
		return c, fmt.Errorf("SSO_ISSUER and SSO_OWNER_EMAIL are set together or not at all")
	}
	c.DatabasePath = env("DATABASE_PATH", filepath.Join(c.DataDir, "storage.db"))

	maxMB, err := strconv.ParseInt(env("MAX_UPLOAD_MB", "0"), 10, 64)
	if err != nil || maxMB < 0 {
		return c, fmt.Errorf("MAX_UPLOAD_MB must be a non-negative number")
	}
	c.MaxUploadBytes = maxMB << 20

	quotaMB, err := strconv.ParseInt(env("QUOTA_MB", "0"), 10, 64)
	if err != nil || quotaMB < 0 {
		return c, fmt.Errorf("QUOTA_MB must be a non-negative number")
	}
	c.QuotaBytes = quotaMB << 20

	days, err := strconv.Atoi(env("TRASH_DAYS", "30"))
	if err != nil || days < 0 {
		return c, fmt.Errorf("TRASH_DAYS must be a non-negative number")
	}
	c.TrashRetention = time.Duration(days) * 24 * time.Hour

	c.TrustProxy, err = strconv.ParseBool(env("TRUST_PROXY", "false"))
	if err != nil {
		return c, fmt.Errorf("TRUST_PROXY must be true or false")
	}
	return c, nil
}
