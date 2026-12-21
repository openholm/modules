package forms

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// tokenTTL is how long a form token is accepted.
const tokenTTL = 24 * time.Hour

var (
	// ErrTokenExpired means the token is older than 24 hours.
	ErrTokenExpired = errors.New("forms: token expired")
	// ErrTokenBad means the token is malformed, for another form or not signed with the key.
	ErrTokenBad = errors.New("forms: bad token")
)

// Issue returns a token for form formID issued at now: "<form id>.<unix ms>.<nonce>.<signature>", the signature an
// HMAC-SHA256 of the rest with key. The nonce is random, so every page view gets a token of its own.
func Issue(key []byte, formID int64, now time.Time) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("forms: crypto/rand: " + err.Error())
	}
	body := strconv.FormatInt(formID, 10) + "." + strconv.FormatInt(now.UnixMilli(), 10) + "." + hex.EncodeToString(b[:])
	return body + "." + sign(key, body)
}

// Check verifies tok for form formID at now and returns when it was issued and its nonce: ErrTokenBad for a token
// that is malformed, of another form, not signed with key or issued in the future; ErrTokenExpired for one older
// than 24 hours.
func Check(key []byte, tok string, formID int64, now time.Time) (issued time.Time, nonce string, err error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 4 {
		return time.Time{}, "", ErrTokenBad
	}
	body := strings.Join(parts[:3], ".")
	if !hmac.Equal([]byte(parts[3]), []byte(sign(key, body))) {
		return time.Time{}, "", ErrTokenBad
	}
	id, err1 := strconv.ParseInt(parts[0], 10, 64)
	ms, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || id != formID || parts[2] == "" {
		return time.Time{}, "", ErrTokenBad
	}
	issued = time.UnixMilli(ms)
	switch {
	case issued.After(now.Add(time.Minute)): // a little clock drift between processes is fine
		return time.Time{}, "", ErrTokenBad
	case now.Sub(issued) > tokenTTL:
		return time.Time{}, "", ErrTokenExpired
	}
	return issued, parts[2], nil
}

func sign(key []byte, body string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
