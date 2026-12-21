package forms_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"openholm.com/core/db"
	"openholm.com/modules/forms"
)

func TestJudge(t *testing.T) {
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	opened := now.Add(-time.Minute)
	words := func(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }
	for _, c := range []struct {
		name     string
		issued   time.Time
		honeypot string
		values   []string
		want     forms.Verdict
	}{
		{"clean", opened, "", []string{"Ann", "ann@example.com", "Hello there, see https://example.com"}, forms.Verdict{}},
		{"honeypot", opened, "http://spam.example", []string{"Ann"},
			forms.Verdict{Spam: true, Reason: "A hidden field was filled — robots fill every field"}},
		{"too fast", now.Add(-2 * time.Second), "", []string{"Ann"},
			forms.Verdict{Spam: true, Reason: "Sent 2 seconds after the page opened"}},
		{"one second", now.Add(-1500 * time.Millisecond), "", []string{"Ann"},
			forms.Verdict{Spam: true, Reason: "Sent 1 second after the page opened"}},
		{"three seconds is fine", now.Add(-3 * time.Second), "", []string{"Ann"}, forms.Verdict{}},
		{"links", opened, "", []string{"Buy", "https://a.example www.b.example <a href=\"http://c.example\">x</a> " + words(35)},
			forms.Verdict{Spam: true, Reason: "Mostly links — 3 links in 40 words"}},
		{"two links are fine", opened, "", []string{"see https://a.example and http://b.example"}, forms.Verdict{}},
	} {
		g := forms.NewGuard(nil, nil)
		if got := g.Judge(1, "10.0.0.1", c.issued, now, c.honeypot, c.values); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestJudgeOneAddress(t *testing.T) {
	for name, g := range guards(t) {
		t.Run(name, func(t *testing.T) {
			start := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
			judge := func(site int64, ip string, at time.Time) forms.Verdict {
				return g.Judge(site, ip, at.Add(-time.Minute), at, "", []string{"hi"})
			}
			for i := range 3 {
				if v := judge(1, "10.0.0.1", start.Add(time.Duration(i)*time.Minute)); v.Spam || v.Drop {
					t.Fatalf("submit %d: %+v", i+1, v)
				}
			}
			// Another address and another site keep their own counts.
			if v := judge(1, "10.0.0.2", start.Add(3*time.Minute)); v.Spam {
				t.Errorf("other address: %+v", v)
			}
			if v := judge(2, "10.0.0.1", start.Add(3*time.Minute)); v.Spam {
				t.Errorf("other site: %+v", v)
			}
			want := forms.Verdict{Spam: true, Reason: "Sent 4 messages in 10 minutes from one address"}
			if v := judge(1, "10.0.0.1", start.Add(4*time.Minute)); v != want {
				t.Errorf("4th submit: %+v, want %+v", v, want)
			}
			// Ten minutes after the 4th the window is empty again.
			if v := judge(1, "10.0.0.1", start.Add(14*time.Minute+time.Second)); v.Spam {
				t.Errorf("after the window: %+v", v)
			}
		})
	}
}

func TestJudgeFlood(t *testing.T) {
	for name, g := range guards(t) {
		t.Run(name, func(t *testing.T) {
			start := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
			for i := range 20 {
				at := start.Add(time.Duration(i) * 2 * time.Minute)
				if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); v.Drop {
					t.Fatalf("submit %d dropped", i+1)
				}
			}
			at := start.Add(50 * time.Minute)
			if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); !v.Drop {
				t.Errorf("21st in an hour: %+v, want Drop", v)
			}
			// An hour after the first ones the address is free again.
			at = start.Add(2 * time.Hour)
			if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); v.Drop || v.Spam {
				t.Errorf("an hour later: %+v", v)
			}
		})
	}
}

// testKey stands in for the installation's forms.key.
func testKey() ([]byte, error) { return []byte("0123456789abcdef0123456789abcdef"), nil }

// guards are a Guard on memory only (no database) and one on the database of an Openholm copy (forms_flood): both keep
// the same limits.
func guards(t *testing.T) map[string]*forms.Guard {
	t.Helper()
	return map[string]*forms.Guard{"memory": forms.NewGuard(nil, nil), "database": forms.NewGuard(newEnv(t).db, testKey)}
}

// Two copies of Openholm on one database count an address's messages together: the flood limit does not grow with the
// number of copies, and the address is stored only as a keyed hash.
func TestFloodSharedByTwoCopies(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	b2, err := db.Open(ctx, db.Options{Path: filepath.Join(e.dir, "openholm.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b2.Close() })
	a, b := forms.NewGuard(e.db, testKey), forms.NewGuard(b2, testKey)
	start := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	for i := range 20 {
		g := a
		if i%2 == 1 {
			g = b
		}
		at := start.Add(time.Duration(i) * 2 * time.Minute)
		if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); v.Drop {
			t.Fatalf("submit %d dropped", i+1)
		}
	}
	at := start.Add(50 * time.Minute)
	for name, g := range map[string]*forms.Guard{"A": a, "B": b} {
		if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); !v.Drop {
			t.Errorf("copy %s: past 20 in an hour over two copies: %+v, want Drop", name, v)
		}
	}
	var raw int
	if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM forms_flood WHERE key LIKE ?`, "%10.0.0.1%").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != 0 {
		t.Errorf("%d rows hold the address in clear", raw)
	}
	// Past the limit only "over it" matters: an address keeps at most 21 rows.
	for range 10 {
		a.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil)
	}
	var rows int
	if err := e.db.QueryRowContext(ctx, `SELECT count(*) FROM forms_flood`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 21 {
		t.Errorf("rows of one address = %d, want 21", rows)
	}

	// Messages at once on both copies: the 10-minute count sees every one of them.
	start = start.Add(3 * time.Hour)
	var wg sync.WaitGroup
	var spam atomic.Int32
	for i := range 8 {
		g := a
		if i%2 == 1 {
			g = b
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v := g.Judge(1, "10.0.0.9", start.Add(-time.Minute), start, "", []string{"hi"}); v.Spam {
				spam.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := spam.Load(); n != 8-3 {
		t.Errorf("%d of 8 parallel messages judged spam, want 5 (3 pass in 10 minutes)", n)
	}
}

// A Guard whose database fails judges by this copy's own counts: the limits still hold, and a broken table does
// not refuse every message.
func TestFloodDatabaseErrorFallsBackToMemory(t *testing.T) {
	e := newEnv(t)
	if _, err := e.db.ExecContext(context.Background(), `DROP TABLE forms_flood`); err != nil {
		t.Fatal(err)
	}
	g := forms.NewGuard(e.db, testKey)
	start := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	for i := range 20 {
		at := start.Add(time.Duration(i) * 2 * time.Minute)
		if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); v.Drop {
			t.Fatalf("submit %d dropped", i+1)
		}
	}
	at := start.Add(50 * time.Minute)
	if v := g.Judge(1, "10.0.0.1", at.Add(-time.Minute), at, "", nil); !v.Drop {
		t.Errorf("21st in an hour: %+v, want Drop", v)
	}
}
