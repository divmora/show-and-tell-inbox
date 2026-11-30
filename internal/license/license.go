// Package license checks Divmora licence keys for the ShowAndTell Inbox and
// turns them into plan limits and paid features.
//
// The Inbox works without a key on the free tier. A valid key raises the
// limits and unlocks paid features. An expired key keeps working for a grace
// period, then the Inbox falls back to the free tier; recordings are never
// locked.
package license

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	lg "github.com/divmora/license-go/pkg/license"
)

// Product is the product ID licence keys must carry.
const Product = "show-and-tell-inbox"

// Feature is a paid capability unlocked by a licence key.
type Feature string

// Paid features. Free-tier capabilities (ingest, replay, share links,
// webhooks) are not listed: they never need a key.
const (
	Comments          Feature = "comments"           // comments, status and assignees on recordings
	ConnectorsCore    Feature = "connectors_core"    // Jira, Linear, GitHub Issues, Slack
	ConnectorsSupport Feature = "connectors_support" // Zendesk, Freshdesk, Intercom
	SSO               Feature = "sso"                // OIDC single sign-on and custom roles
	Audit             Feature = "audit"              // audit log and export
	Redaction         Feature = "redaction"          // server-side PII redaction rules
	AISummary         Feature = "ai_summary"         // recording to repro steps
)

// All lists every paid feature.
var All = []Feature{Comments, ConnectorsCore, ConnectorsSupport, SSO, Audit, Redaction, AISummary}

// Titles are human-readable names for error messages and the status API.
var Titles = map[Feature]string{
	Comments:          "Comments, status and assignees",
	ConnectorsCore:    "Jira, Linear, GitHub Issues and Slack connectors",
	ConnectorsSupport: "Zendesk, Freshdesk and Intercom connectors",
	SSO:               "OIDC single sign-on and custom roles",
	Audit:             "Audit log",
	Redaction:         "Server-side redaction rules",
	AISummary:         "AI summaries",
}

// Tiers maps a plan to the features it includes.
var Tiers = lg.TierFeatures{
	"pro":        {string(Comments), string(ConnectorsCore)},
	"enterprise": {"*"},
	"trial":      {"*"},
}

// Grace is how long an expired key keeps working when the key sets none.
const Grace = 14 * 24 * time.Hour

// Limits are plan limits. Zero means unlimited.
type Limits struct {
	Projects      int `json:"projects"`
	Users         int `json:"users"`
	RetentionDays int `json:"retention_days"`
}

// Free is the free tier: no key, an invalid key, or an expired key past grace.
var Free = Limits{Projects: 1, Users: 3, RetentionDays: 30}

// planLimits are the defaults per plan; a key's own "limits" claim overrides them.
var planLimits = map[string]Limits{
	"pro":        {Projects: 0, Users: 25, RetentionDays: 365},
	"enterprise": {},
	"trial":      {},
}

// ErrFormat is returned for an empty key.
var ErrFormat = errors.New("not a Divmora license key")

// State is the licence state.
type State string

// Licence states.
const (
	None    State = "none"    // no key: free tier
	Active  State = "active"  // valid
	InGrace State = "grace"   // expired, still within the grace period
	Expired State = "expired" // past grace: free tier
	Invalid State = "invalid" // could not be verified: free tier
)

// Status is the licence status reported by the API.
type Status struct {
	State      State     `json:"state"`
	Source     string    `json:"source,omitempty"`
	ID         string    `json:"id,omitempty"`
	Customer   string    `json:"customer,omitempty"`
	Plan       string    `json:"plan,omitempty"`
	Expires    time.Time `json:"expires_at,omitzero"`
	GraceUntil time.Time `json:"grace_until,omitzero"`
	Features   []Feature `json:"features"`
	Limits     Limits    `json:"limits"`
	Error      string    `json:"error,omitempty"`
}

// Manager holds the installed licence. It is safe for concurrent use.
type Manager struct {
	v   *lg.Validator
	now func() time.Time

	mu     sync.RWMutex
	claims *lg.Claims
	source string
	err    error
}

// New returns a Manager that verifies keys with v.
func New(v *lg.Validator) *Manager { return &Manager{v: v, now: time.Now} }

// NewValidator returns a validator for Inbox keys signed by ring. Expired keys
// still verify so the grace period can apply.
func NewValidator(ring *lg.KeyRing) (*lg.Validator, error) {
	return lg.NewValidatorWithKeyRing(ring, lg.WithProduct(Product), lg.WithAllowExpired(true))
}

// SetClock replaces the clock (tests).
func (m *Manager) SetClock(now func() time.Time) { m.now = now }

// Install verifies and installs key. An empty key removes the licence.
func (m *Manager) Install(key, source string) error {
	var c *lg.Claims
	if k := strings.TrimSpace(key); k != "" {
		var err error
		if c, err = m.v.Verify(k); err != nil {
			return err
		}
	} else {
		source = ""
	}
	m.mu.Lock()
	m.claims, m.source, m.err = c, source, nil
	m.mu.Unlock()
	return nil
}

// Fail records a key that could not be verified; the Inbox runs the free tier.
func (m *Manager) Fail(source string, err error) {
	m.mu.Lock()
	m.claims, m.source, m.err = nil, source, err
	m.mu.Unlock()
}

func grace(c *lg.Claims) time.Duration {
	if c.GracePeriodDays > 0 {
		return time.Duration(c.GracePeriodDays) * 24 * time.Hour
	}
	return Grace
}

func (m *Manager) state() (State, *lg.Claims) {
	if m.claims == nil {
		if m.err != nil {
			return Invalid, nil
		}
		return None, nil
	}
	c, now := m.claims, m.now()
	switch {
	case !c.NotBefore.IsZero() && now.Before(c.NotBefore):
		return Invalid, c
	case c.ExpiresAt.IsZero() || now.Before(c.ExpiresAt):
		return Active, c
	case now.Before(c.ExpiresAt.Add(grace(c))):
		return InGrace, c
	}
	return Expired, c
}

func usable(st State) bool { return st == Active || st == InGrace }

// Has reports whether the installed licence grants f right now.
func (m *Manager) Has(f Feature) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	return usable(st) && c.HasFeatureWithTiers(string(f), Tiers)
}

// Limits returns the limits in force right now.
func (m *Manager) Limits() Limits {
	if m == nil {
		return Free
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	if !usable(st) {
		return Free
	}
	return limitsFor(c)
}

func limitsFor(c *lg.Claims) Limits {
	l, ok := planLimits[strings.ToLower(c.Plan)]
	if !ok {
		// An unknown plan keeps the free limits unless the key states its own.
		l = Free
	}
	if v, ok := c.Limits["projects"]; ok {
		l.Projects = int(v)
	}
	if v, ok := c.Limits["users"]; ok {
		l.Users = int(v)
	}
	if v, ok := c.Limits["retention_days"]; ok {
		l.RetentionDays = int(v)
	}
	return l
}

// Status reports the licence for the API.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{State: None, Features: []Feature{}, Limits: Free}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, c := m.state()
	out := Status{State: st, Source: m.source, Features: []Feature{}, Limits: Free}
	if m.err != nil {
		out.Error = m.err.Error()
	}
	if c != nil {
		out.ID, out.Customer, out.Plan, out.Expires = c.ID, c.Customer.Name, c.Plan, c.ExpiresAt
		if !c.ExpiresAt.IsZero() {
			out.GraceUntil = c.ExpiresAt.Add(grace(c))
		}
		if usable(st) {
			out.Limits = limitsFor(c)
			for _, f := range All {
				if c.HasFeatureWithTiers(string(f), Tiers) {
					out.Features = append(out.Features, f)
				}
			}
		}
	}
	return out
}

// Error is returned when a paid feature is used without a licence for it.
type Error struct{ Feature Feature }

func (e *Error) Error() string {
	return fmt.Sprintf("%s needs a Divmora licence with the %q feature (see https://show-and-tell.divmora.com/pricing.html or contact licensing@divmora.com)", Titles[e.Feature], e.Feature)
}

// Require returns an *Error unless the licence grants f.
func (m *Manager) Require(f Feature) error {
	if m.Has(f) {
		return nil
	}
	return &Error{Feature: f}
}
