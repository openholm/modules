package forms

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
)

// Anti-spam thresholds: built in, no settings.
const (
	minFillTime   = 3 * time.Second  // sent sooner after the page opened is spam
	maxLinks      = 2                // more links over all fields is spam
	addressWindow = 10 * time.Minute // more than addressMax messages from one address in it is spam
	addressMax    = 3
	floodWindow   = time.Hour // more than floodMax messages from one address in it are refused
	floodMax      = 20
	sweepEvery    = 10 * time.Minute // how often addresses gone quiet are forgotten
	dailySpamCap  = 200              // spam stored per site and UTC day; more is only counted

	// floodStamp is the time of a message in forms_flood: UTC with nanoseconds, fixed width, so text order is time
	// order.
	floodStamp = "2006-01-02T15:04:05.000000000Z"
	// floodTimeout bounds the guard's database step: Judge takes no context.
	floodTimeout = 5 * time.Second
)

// linkRe finds one link: an <a> tag, an http(s) address or a www. name. A tag's href is part of its match, so a
// link counts once.
var linkRe = regexp.MustCompile(`(?i)<a\b[^>]*>?|https?://\S*|www\.\S*`)

// Verdict is what the Guard says about a message: Spam with the reason the Spam folder shows, or Drop (a flood:
// refuse it, store nothing).
type Verdict struct {
	Spam   bool
	Reason string
	Drop   bool
}

// Guard judges messages. It keeps the times of recent messages per site and address in the database (forms_flood), so
// every copy of Openholm on it counts an address's messages together. The address is stored only as a keyed hash
// (HMAC-SHA256 under the installation's forms.key): never in clear.
//
// When the database step fails (or the key cannot be read) the message is counted in this copy's memory instead and
// the failure is logged: the limits still hold per copy, and a broken table never refuses every message. The message
// itself is stored in the database right after, so a database that is down refuses it there anyway; failing closed
// here would only turn a passing error into lost messages.
type Guard struct {
	db  *bun.DB                // nil: memory only
	key func() ([]byte, error) // hashes the addresses in forms_flood

	mu        sync.Mutex
	seen      map[guardKey][]time.Time // memory counts: times within floodWindow, oldest first
	lastSweep time.Time
}

type guardKey struct {
	site int64
	ip   string
}

// NewGuard returns a Guard counting on d (the forms migrations applied), hashing the addresses with the key key
// returns; with a nil d it counts in memory only.
func NewGuard(d *bun.DB, key func() ([]byte, error)) *Guard {
	return &Guard{db: d, key: key, seen: map[guardKey][]time.Time{}}
}

// Judge counts a message to site siteID from address ip sent at now with a token issued at issued, and judges it by
// the hidden field's value honeypot and the values of the fields: a flood first, then the honeypot, the time to fill
// the form, the links and the messages from the address.
func (g *Guard) Judge(siteID int64, ip string, issued, now time.Time, honeypot string, values []string) Verdict {
	k := guardKey{siteID, ip}
	var recent, hour int
	if g.db == nil {
		recent, hour = g.count(k, now)
	} else if r, h, err := g.countDB(k, now); err != nil {
		slog.Error("forms: flood guard: database count failed; counting on this copy alone", "site", siteID, "err", err)
		recent, hour = g.count(k, now)
	} else {
		recent, hour = r, h
	}
	if hour > floodMax {
		return Verdict{Drop: true}
	}
	if strings.TrimSpace(honeypot) != "" {
		return Verdict{Spam: true, Reason: "A hidden field was filled — robots fill every field"}
	}
	if took := now.Sub(issued); took < minFillTime {
		n := int(took / time.Second)
		return Verdict{Spam: true, Reason: fmt.Sprintf("Sent %d %s after the page opened", n, plural(n, "second", "seconds"))}
	}
	links, words := 0, 0
	for _, v := range values {
		links += len(linkRe.FindAllStringIndex(v, -1))
		words += len(strings.Fields(v))
	}
	if links > maxLinks {
		return Verdict{Spam: true, Reason: fmt.Sprintf("Mostly links — %d links in %d %s", links, words, plural(words, "word", "words"))}
	}
	if recent > addressMax {
		return Verdict{Spam: true, Reason: fmt.Sprintf("Sent %d messages in 10 minutes from one address", recent)}
	}
	return Verdict{}
}

// countDB is count on the database: it records a message of k at now in forms_flood and returns how many k sent
// within addressWindow and floodWindow, this one included. The row lock forms.flood:<site> makes messages at once,
// on any copy, count one after the other.
func (g *Guard) countDB(k guardKey, now time.Time) (recent, hour int, err error) {
	secret, err := g.key()
	if err != nil {
		return 0, 0, err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("forms.flood\x00" + k.ip)) // apart from the token MACs under the same key
	key := strconv.FormatInt(k.site, 10) + ":" + hex.EncodeToString(mac.Sum(nil))
	stamp := func(t time.Time) string { return t.UTC().Format(floodStamp) }
	ctx, cancel := context.WithTimeout(context.Background(), floodTimeout)
	defer cancel()
	err = g.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if err := db.Lock(ctx, tx, "forms.flood:"+strconv.FormatInt(k.site, 10)); err != nil {
			return err
		}
		// Older than floodWindow counts no more, for any address.
		if _, err := tx.ExecContext(ctx, `DELETE FROM forms_flood WHERE at < ?`, stamp(now.Add(-floodWindow))); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO forms_flood (key, at) VALUES (?, ?)`, key, stamp(now)); err != nil {
			return err
		}
		// Past the flood limit only "over it" matters: keep the newest floodMax+1, so replays cannot grow the table.
		if _, err := tx.ExecContext(ctx, `DELETE FROM forms_flood WHERE key = ? AND id NOT IN
			(SELECT id FROM forms_flood WHERE key = ? ORDER BY at DESC, id DESC LIMIT ?)`, key, key, floodMax+1); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(SUM(CASE WHEN at >= ? THEN 1 ELSE 0 END), 0)
			FROM forms_flood WHERE key = ?`, stamp(now.Add(-addressWindow)), key).Scan(&hour, &recent)
	})
	return recent, hour, err
}

// count records a message of k at now in this copy's memory and returns how many k sent within addressWindow and
// floodWindow, this one included.
func (g *Guard) count(k guardKey, now time.Time) (recent, hour int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Sub(g.lastSweep) > sweepEvery {
		for key, ts := range g.seen {
			if ts = prune(ts, now); len(ts) == 0 {
				delete(g.seen, key)
			} else {
				g.seen[key] = ts
			}
		}
		g.lastSweep = now
	}
	ts := append(prune(g.seen[k], now), now)
	if len(ts) > floodMax+1 {
		// Past the flood limit only "over it" matters: keep the newest floodMax+1, so replays cannot grow memory.
		ts = append([]time.Time(nil), ts[len(ts)-(floodMax+1):]...)
	}
	g.seen[k] = ts
	for _, t := range ts {
		if now.Sub(t) <= addressWindow {
			recent++
		}
	}
	return recent, len(ts)
}

// prune drops the times older than floodWindow.
func prune(ts []time.Time, now time.Time) []time.Time {
	i := 0
	for i < len(ts) && now.Sub(ts[i]) > floodWindow {
		i++
	}
	return ts[i:]
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
