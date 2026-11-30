package ingest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Ticket authorises one presigned PUT upload of one file.
type Ticket struct {
	ProjectID   string `json:"p"`
	RecordingID string `json:"r"`
	FileType    string `json:"t"`
	MimeType    string `json:"m"`
	Ext         string `json:"x"`
	Expires     int64  `json:"e"`
}

var (
	errTicketInvalid = errors.New("invalid upload ticket")
	errTicketExpired = errors.New("upload ticket expired")
)

// signTicket encodes t as "<payload>.<hmac>", both base64url.
func signTicket(secret []byte, t Ticket) (string, error) {
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(secret, payload)), nil
}

// verifyTicket checks the signature and expiry of token.
func verifyTicket(secret []byte, token string, now time.Time) (Ticket, error) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return Ticket{}, errTicketInvalid
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, mac(secret, payload)) {
		return Ticket{}, errTicketInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Ticket{}, errTicketInvalid
	}
	var t Ticket
	if err := json.Unmarshal(raw, &t); err != nil {
		return Ticket{}, errTicketInvalid
	}
	if now.Unix() > t.Expires {
		return Ticket{}, errTicketExpired
	}
	return t, nil
}

func mac(secret []byte, payload string) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte("sat-inbox-ticket.v1." + payload))
	return h.Sum(nil)
}
