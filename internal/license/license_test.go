package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	lg "github.com/divmora/license-go/pkg/license"
)

type testKey struct {
	priv ed25519.PrivateKey
	ring *lg.KeyRing
}

func newTestKey(t *testing.T) *testKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &testKey{priv: priv, ring: lg.NewKeyRing(pub)}
}

func (k *testKey) sign(t *testing.T, c lg.Claims) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return lg.EncodeToken(raw, ed25519.Sign(k.priv, []byte("DIV1."+payload)))
}

func (k *testKey) claims(plan string, expires time.Time) lg.Claims {
	now := time.Now().UTC().Truncate(time.Second)
	return lg.Claims{
		ID:        "7b0c6f1e-3f43-4a52-9d1e-2b8f0a9c1d11",
		Customer:  lg.Customer{Name: "Test Co"},
		Product:   Product,
		Plan:      plan,
		IssuedAt:  now.Add(-48 * time.Hour),
		ExpiresAt: expires,
	}
}

func (k *testKey) manager(t *testing.T) *Manager {
	t.Helper()
	v, err := NewValidator(k.ring)
	if err != nil {
		t.Fatal(err)
	}
	return New(v)
}

func TestNoKeyIsFreeTier(t *testing.T) {
	m := newTestKey(t).manager(t)
	if got := m.Limits(); got != Free {
		t.Errorf("Limits = %+v, want %+v", got, Free)
	}
	if m.Has(Comments) {
		t.Error("free tier must not grant comments")
	}
	if st := m.Status(); st.State != None || len(st.Features) != 0 {
		t.Errorf("Status = %+v", st)
	}
	var nilManager *Manager
	if nilManager.Limits() != Free || nilManager.Has(SSO) {
		t.Error("nil manager must behave as the free tier")
	}
}

func TestPlans(t *testing.T) {
	k := newTestKey(t)
	future := time.Now().Add(30 * 24 * time.Hour)
	tests := []struct {
		plan     string
		limits   Limits
		has, not []Feature
	}{
		{"pro", Limits{Projects: 0, Users: 25, RetentionDays: 365}, []Feature{Comments, ConnectorsCore}, []Feature{SSO, ConnectorsSupport, Audit}},
		{"enterprise", Limits{}, All, nil},
		{"trial", Limits{}, All, nil},
	}
	for _, tt := range tests {
		t.Run(tt.plan, func(t *testing.T) {
			m := k.manager(t)
			if err := m.Install(k.sign(t, k.claims(tt.plan, future)), "env"); err != nil {
				t.Fatal(err)
			}
			if got := m.Limits(); got != tt.limits {
				t.Errorf("Limits = %+v, want %+v", got, tt.limits)
			}
			for _, f := range tt.has {
				if !m.Has(f) {
					t.Errorf("%s should be granted", f)
				}
			}
			for _, f := range tt.not {
				if m.Has(f) {
					t.Errorf("%s should not be granted", f)
				}
				var e *Error
				if err := m.Require(f); !errors.As(err, &e) || e.Feature != f {
					t.Errorf("Require(%s) = %v", f, err)
				}
			}
		})
	}
}

func TestKeyLimitsOverridePlan(t *testing.T) {
	k := newTestKey(t)
	c := k.claims("pro", time.Now().Add(time.Hour))
	c.Limits = map[string]int64{"users": 40, "retention_days": 90}
	m := k.manager(t)
	if err := m.Install(k.sign(t, c), "env"); err != nil {
		t.Fatal(err)
	}
	if got := m.Limits(); got != (Limits{Projects: 0, Users: 40, RetentionDays: 90}) {
		t.Errorf("Limits = %+v", got)
	}
}

func TestGraceThenFree(t *testing.T) {
	k := newTestKey(t)
	expires := time.Now().Add(-time.Hour)
	m := k.manager(t)
	if err := m.Install(k.sign(t, k.claims("enterprise", expires)), "env"); err != nil {
		t.Fatal(err)
	}

	// One hour after expiry: still within the 14-day grace period.
	if st := m.Status(); st.State != InGrace || !m.Has(SSO) || m.Limits() != (Limits{}) {
		t.Errorf("in grace: state=%s limits=%+v", st.State, m.Limits())
	}

	// Past grace: free tier again.
	m.SetClock(func() time.Time { return expires.Add(Grace + time.Minute) })
	if st := m.Status(); st.State != Expired || m.Has(SSO) || m.Limits() != Free {
		t.Errorf("past grace: state=%s limits=%+v", st.State, m.Limits())
	}
}

func TestRejectsOtherProductsAndKeys(t *testing.T) {
	k := newTestKey(t)
	m := k.manager(t)

	other := k.claims("enterprise", time.Now().Add(time.Hour))
	other.Product = "code-review-console"
	if err := m.Install(k.sign(t, other), "env"); err == nil {
		t.Error("a key for another product must be rejected")
	}

	stranger := newTestKey(t)
	if err := m.Install(stranger.sign(t, stranger.claims("enterprise", time.Now().Add(time.Hour))), "env"); err == nil {
		t.Error("a key signed by an unknown key must be rejected")
	}

	m.Fail("env", errors.New("bad key"))
	if st := m.Status(); st.State != Invalid || st.Error == "" || m.Limits() != Free {
		t.Errorf("after Fail: %+v", st)
	}
}

func TestDefaultKeyRingLoads(t *testing.T) {
	if Default() == nil {
		t.Fatal("Default returned nil")
	}
}
