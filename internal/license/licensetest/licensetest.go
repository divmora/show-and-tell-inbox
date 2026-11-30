// Package licensetest issues licence keys signed by a throwaway key, for tests.
package licensetest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	lg "github.com/divmora/license-go/pkg/license"
	"github.com/divmora/show-and-tell-inbox/internal/license"
)

// Key is a throwaway signing key and the ring that trusts it.
type Key struct {
	priv ed25519.PrivateKey
	Ring *lg.KeyRing
}

// NewKey returns a fresh signing key.
func NewKey(t testing.TB) *Key {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &Key{priv: priv, Ring: lg.NewKeyRing(pub)}
}

// Issue signs an Inbox key for plan that expires after d.
func (k *Key) Issue(t testing.TB, plan string, d time.Duration) string {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	raw, err := json.Marshal(lg.Claims{
		ID: "7b0c6f1e-3f43-4a52-9d1e-2b8f0a9c1d11", Customer: lg.Customer{Name: "Test Co"},
		Product: license.Product, Plan: plan, IssuedAt: now.Add(-time.Hour), ExpiresAt: now.Add(d),
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return lg.EncodeToken(raw, ed25519.Sign(k.priv, []byte("DIV1."+payload)))
}

// Manager returns a Manager that trusts k, with no key installed.
func (k *Key) Manager(t testing.TB) *license.Manager {
	t.Helper()
	v, err := license.NewValidator(k.Ring)
	if err != nil {
		t.Fatal(err)
	}
	return license.New(v)
}

// Plan returns a Manager with a valid key for plan installed, plus the Key.
func Plan(t testing.TB, plan string) (*license.Manager, *Key) {
	t.Helper()
	k := NewKey(t)
	m := k.Manager(t)
	if err := m.Install(k.Issue(t, plan, 24*time.Hour), "env"); err != nil {
		t.Fatal(err)
	}
	return m, k
}
