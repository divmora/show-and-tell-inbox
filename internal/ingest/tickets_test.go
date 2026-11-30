package ingest

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTicketRoundTrip(t *testing.T) {
	secret := []byte(strings.Repeat("k", 32))
	now := time.Unix(1_800_000_000, 0)
	want := Ticket{ProjectID: "p", RecordingID: "r", FileType: "recording", MimeType: "video/webm", Ext: ".webm", Expires: now.Add(time.Minute).Unix()}
	token, err := signTicket(secret, want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := verifyTicket(secret, token, now)
	if err != nil || got != want {
		t.Fatalf("verify = %+v, %v", got, err)
	}

	if _, err := verifyTicket(secret, token, now.Add(2*time.Minute)); !errors.Is(err, errTicketExpired) {
		t.Errorf("expired ticket: %v", err)
	}
	if _, err := verifyTicket([]byte(strings.Repeat("x", 32)), token, now); !errors.Is(err, errTicketInvalid) {
		t.Errorf("wrong secret: %v", err)
	}

	// Changing the payload breaks the signature.
	payload, sig, _ := strings.Cut(token, ".")
	tampered := strings.ToUpper(payload[:1]) + payload[1:]
	if tampered == payload {
		tampered = strings.ToLower(payload[:1]) + payload[1:]
	}
	if _, err := verifyTicket(secret, tampered+"."+sig, now); !errors.Is(err, errTicketInvalid) {
		t.Errorf("tampered payload: %v", err)
	}
	for _, bad := range []string{"", ".", "abc", "abc.", ".abc", "a.b.c"} {
		if _, err := verifyTicket(secret, bad, now); !errors.Is(err, errTicketInvalid) {
			t.Errorf("verifyTicket(%q) = %v", bad, err)
		}
	}
}

func TestNormalizeType(t *testing.T) {
	tests := map[string][2]string{
		"video/webm;codecs=vp9,opus": {"video/webm", ".webm"},
		"VIDEO/MP4":                  {"video/mp4", ".mp4"},
		"application/json":           {"application/json", ".json"},
		"text/html; charset=utf-8":   {"text/html", ".html"},
		"image/svg+xml":              {"application/octet-stream", ".bin"},
		"":                           {"application/octet-stream", ".bin"},
		"../../etc/passwd":           {"application/octet-stream", ".bin"},
	}
	for in, want := range tests {
		mt, ext := normalizeType(in)
		if mt != want[0] || ext != want[1] {
			t.Errorf("normalizeType(%q) = %q, %q; want %q, %q", in, mt, ext, want[0], want[1])
		}
	}
}
