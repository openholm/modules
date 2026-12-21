package forms_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"openholm.com/modules/forms"
)

func TestTokenRoundTrip(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	tok := forms.Issue(key, 7, now)
	issued, nonce, err := forms.Check(key, tok, 7, now.Add(time.Hour))
	if err != nil || !issued.Equal(now) || nonce == "" {
		t.Fatalf("Check = %v %q %v", issued, nonce, err)
	}
	if again := forms.Issue(key, 7, now); again == tok {
		t.Error("two tokens share a nonce")
	}
	if _, _, err := forms.Check(key, tok, 7, now.Add(24*time.Hour-time.Second)); err != nil {
		t.Errorf("token at 24h minus 1s: %v", err)
	}
	if _, _, err := forms.Check(key, tok, 7, now.Add(24*time.Hour+time.Second)); !errors.Is(err, forms.ErrTokenExpired) {
		t.Errorf("token after 24h: %v", err)
	}
}

func TestTokenBad(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	tok := forms.Issue(key, 7, now)
	flip := []byte(tok)
	flip[len(flip)-2] ^= 1
	for name, c := range map[string]struct {
		key []byte
		tok string
		id  int64
		at  time.Time
	}{
		"other form":   {key, tok, 8, now},
		"other key":    {[]byte("ffffffffffffffffffffffffffffffff"), tok, 7, now},
		"tampered":     {key, string(flip), 7, now},
		"empty":        {key, "", 7, now},
		"garbage":      {key, "a.b.c.d", 7, now},
		"future issue": {key, tok, 7, now.Add(-time.Hour)},
		"extra part":   {key, tok + ".x", 7, now},
		"shifted time": {key, strings.Replace(tok, ".", ".1", 1), 7, now},
	} {
		if _, _, err := forms.Check(c.key, c.tok, c.id, c.at); !errors.Is(err, forms.ErrTokenBad) {
			t.Errorf("%s: err = %v, want ErrTokenBad", name, err)
		}
	}
}
