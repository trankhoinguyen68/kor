package limit

import (
	"testing"
	"time"
)

func TestKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":               "203.0.113.7",
		"6.6.6.6, 203.0.113.7":      "203.0.113.7", // only our proxy's word counts
		"::ffff:203.0.113.7":        "203.0.113.7",
		"2001:db8:1:2:3:4:5:6":      "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff::1": "2001:db8:1:2::/64",
		"":                          "",
	} {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRateIsPerCallerAndRefills(t *testing.T) {
	now := time.Unix(1000, 0)
	l := &Limiter{Rate: 10, Burst: 20, now: func() time.Time { return now }}
	spend := func(key string) (n int) {
		for l.Allow(key) {
			n++
		}
		return n
	}
	if n := spend("a"); n != 20 {
		t.Errorf("burst %d, want 20", n)
	}
	if n := spend("b"); n != 20 {
		t.Errorf("another caller got %d, want 20", n)
	}
	now = now.Add(500 * time.Millisecond)
	if n := spend("a"); n != 5 {
		t.Errorf("after half a second %d, want 5", n)
	}
	now = now.Add(time.Hour)
	l.Allow("b")
	if _, ok := l.m["a"]; ok {
		t.Error("a quiet caller is still remembered")
	}
	if !(*Limiter)(nil).Allow("a") || !l.Allow("") {
		t.Error("no limiter and no address must mean no limit")
	}
}

func TestStreams(t *testing.T) {
	l := &Limiter{Rate: 1, Burst: 1, Streams: 2}
	c1, _ := l.Open("a")
	if _, ok := l.Open("a"); !ok {
		t.Fatal("second stream refused")
	}
	if _, ok := l.Open("a"); ok {
		t.Fatal("third stream allowed")
	}
	if _, ok := l.Open("b"); !ok {
		t.Fatal("another caller refused")
	}
	c1()
	c1()
	if _, ok := l.Open("a"); !ok {
		t.Fatal("refused after one closed")
	}
	if _, ok := l.Open("a"); ok {
		t.Fatal("closing twice freed two")
	}
}
