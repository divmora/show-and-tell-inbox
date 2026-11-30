// Package config loads the Inbox configuration from environment variables.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the runtime configuration of the Inbox.
type Config struct {
	// Addr is the listen address, e.g. ":8080".
	Addr string
	// PublicURL is the externally reachable base URL, used to build upload URLs
	// handed to browsers. Empty means "derive from the request".
	PublicURL string
	// DatabaseURL is a PostgreSQL connection string. Empty uses the in-memory
	// store, which loses all metadata on restart (development only).
	DatabaseURL string
	// DataDir is where recording files are stored on local disk.
	DataDir string
	// AdminToken guards the admin API. Empty disables the admin API.
	AdminToken string
	// Secret signs presigned upload tickets. Generated at startup when unset,
	// which invalidates outstanding tickets on restart.
	Secret []byte
	// SecretGenerated reports that Secret was generated rather than configured.
	SecretGenerated bool
	// LicenseKey is a Divmora licence key (DIV1 token). Empty runs the free tier.
	LicenseKey string
	// LicenseFile is a path to a file holding the licence key.
	LicenseFile string
	// MaxUploadBytes caps the size of a single uploaded file.
	MaxUploadBytes int64
	// RetentionDays, when > 0, deletes recordings older than this many days.
	// The licence's retention limit applies when it is shorter.
	RetentionDays int
	// TicketTTL is how long a presigned upload URL stays valid.
	TicketTTL time.Duration
	// IngestRatePerMinute caps ingest requests per client IP per minute.
	IngestRatePerMinute int
}

// Defaults for optional settings.
const (
	DefaultAddr                = ":8080"
	DefaultDataDir             = "./data"
	DefaultMaxUploadMB         = 500
	DefaultTicketTTL           = 15 * time.Minute
	DefaultIngestRatePerMinute = 120
)

// FromEnv reads the configuration from INBOX_* environment variables.
func FromEnv() (*Config, error) {
	return Load(os.Getenv)
}

// Load reads the configuration through getenv, so tests can supply values.
func Load(getenv func(string) string) (*Config, error) {
	c := &Config{
		Addr:        firstNonEmpty(getenv("INBOX_ADDR"), DefaultAddr),
		PublicURL:   strings.TrimRight(getenv("INBOX_PUBLIC_URL"), "/"),
		DatabaseURL: getenv("INBOX_DATABASE_URL"),
		DataDir:     firstNonEmpty(getenv("INBOX_DATA_DIR"), DefaultDataDir),
		AdminToken:  getenv("INBOX_ADMIN_TOKEN"),
		LicenseKey:  strings.TrimSpace(getenv("INBOX_LICENSE_KEY")),
		LicenseFile: getenv("INBOX_LICENSE_FILE"),
		TicketTTL:   DefaultTicketTTL,
	}

	var errs []error

	maxMB, err := intEnv(getenv, "INBOX_MAX_UPLOAD_MB", DefaultMaxUploadMB)
	if err != nil {
		errs = append(errs, err)
	} else if maxMB <= 0 {
		errs = append(errs, errors.New("INBOX_MAX_UPLOAD_MB must be positive"))
	}
	c.MaxUploadBytes = int64(maxMB) << 20

	if c.RetentionDays, err = intEnv(getenv, "INBOX_RETENTION_DAYS", 0); err != nil {
		errs = append(errs, err)
	} else if c.RetentionDays < 0 {
		errs = append(errs, errors.New("INBOX_RETENTION_DAYS must not be negative"))
	}

	if c.IngestRatePerMinute, err = intEnv(getenv, "INBOX_INGEST_RATE_PER_MINUTE", DefaultIngestRatePerMinute); err != nil {
		errs = append(errs, err)
	} else if c.IngestRatePerMinute <= 0 {
		errs = append(errs, errors.New("INBOX_INGEST_RATE_PER_MINUTE must be positive"))
	}

	if v := getenv("INBOX_TICKET_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("INBOX_TICKET_TTL: %q is not a positive duration", v))
		} else {
			c.TicketTTL = d
		}
	}

	if s := getenv("INBOX_SECRET"); s != "" {
		if len(s) < 32 {
			errs = append(errs, errors.New("INBOX_SECRET must be at least 32 characters"))
		}
		c.Secret = []byte(s)
	} else {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			errs = append(errs, fmt.Errorf("generate secret: %w", err))
		}
		c.Secret = []byte(hex.EncodeToString(b))
		c.SecretGenerated = true
	}

	if c.PublicURL != "" && !strings.HasPrefix(c.PublicURL, "http://") && !strings.HasPrefix(c.PublicURL, "https://") {
		errs = append(errs, fmt.Errorf("INBOX_PUBLIC_URL must start with http:// or https://, got %q", c.PublicURL))
	}

	if c.LicenseKey == "" && c.LicenseFile != "" {
		b, err := os.ReadFile(c.LicenseFile)
		if err != nil {
			errs = append(errs, fmt.Errorf("INBOX_LICENSE_FILE: %w", err))
		} else {
			c.LicenseKey = strings.TrimSpace(string(b))
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return c, nil
}

func intEnv(getenv func(string) string, name string, def int) (int, error) {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %q is not a number", name, v)
	}
	return n, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
