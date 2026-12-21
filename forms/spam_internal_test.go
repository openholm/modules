package forms

import (
	"testing"
	"time"
)

func TestJudgeFloodMemoryCapped(t *testing.T) {
	g := NewGuard(nil, nil)
	start := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	k := guardKey{1, "10.0.0.1"}
	for i := range 5000 {
		at := start.Add(time.Duration(i) * time.Millisecond)
		v := g.Judge(1, k.ip, at.Add(-time.Minute), at, "", nil)
		if i >= floodMax && !v.Drop {
			t.Fatalf("call %d: %+v, want Drop", i+1, v)
		}
		if n := len(g.seen[k]); n > floodMax+1 {
			t.Fatalf("call %d: %d times kept, want at most %d", i+1, n, floodMax+1)
		}
	}
}
