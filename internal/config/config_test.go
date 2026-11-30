package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != DefaultAddr || c.DataDir != DefaultDataDir {
		t.Errorf("addr/dataDir = %q/%q", c.Addr, c.DataDir)
	}
	if c.MaxUploadBytes != DefaultMaxUploadMB<<20 {
		t.Errorf("MaxUploadBytes = %d", c.MaxUploadBytes)
	}
	if c.TicketTTL != DefaultTicketTTL || c.IngestRatePerMinute != DefaultIngestRatePerMinute {
		t.Errorf("ttl/rate = %v/%d", c.TicketTTL, c.IngestRatePerMinute)
	}
	if !c.SecretGenerated || len(c.Secret) < 32 {
		t.Errorf("expected a generated secret, got %d bytes (generated=%v)", len(c.Secret), c.SecretGenerated)
	}
}

func TestLoadValues(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "license.key")
	if err := os.WriteFile(keyFile, []byte("  DIV1.abc \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(env(map[string]string{
		"INBOX_ADDR":                   ":9000",
		"INBOX_PUBLIC_URL":             "https://inbox.example.com/",
		"INBOX_SECRET":                 strings.Repeat("s", 32),
		"INBOX_MAX_UPLOAD_MB":          "10",
		"INBOX_RETENTION_DAYS":         "7",
		"INBOX_TICKET_TTL":             "2m",
		"INBOX_INGEST_RATE_PER_MINUTE": "5",
		"INBOX_LICENSE_FILE":           keyFile,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://inbox.example.com" {
		t.Errorf("PublicURL = %q", c.PublicURL)
	}
	if c.SecretGenerated || c.MaxUploadBytes != 10<<20 || c.RetentionDays != 7 || c.TicketTTL != 2*time.Minute || c.IngestRatePerMinute != 5 {
		t.Errorf("unexpected config: %+v", c)
	}
	if c.LicenseKey != "DIV1.abc" {
		t.Errorf("LicenseKey = %q", c.LicenseKey)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	_, err := Load(env(map[string]string{
		"INBOX_SECRET":         "short",
		"INBOX_MAX_UPLOAD_MB":  "0",
		"INBOX_RETENTION_DAYS": "-1",
		"INBOX_TICKET_TTL":     "soon",
		"INBOX_PUBLIC_URL":     "inbox.example.com",
	}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"INBOX_SECRET", "INBOX_MAX_UPLOAD_MB", "INBOX_RETENTION_DAYS", "INBOX_TICKET_TTL", "INBOX_PUBLIC_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}
