// Package limit bounds what one stranger can ask of the client endpoint.
//
// Callers are told apart by the address the reverse proxy in front of kord
// writes into X-Forwarded-For. A request without one did not come through a
// proxy and is not limited here.
package limit

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Limiter counts requests and open streams per caller. The zero value and nil
// limit nothing.
type Limiter struct {
	Rate    float64 // requests per second, per caller; 0 = unlimited
	Burst   float64 // requests a caller may send at once after a quiet spell
	Streams int     // open streams per caller; 0 = unlimited

	mu    sync.Mutex
	m     map[string]*caller
	swept time.Time
	now   func() time.Time // tests
}

type caller struct {
	tokens  float64
	seen    time.Time
	streams int
}

// Default is generous: a whole office behind one address must fit.
func Default(rate float64) *Limiter {
	return &Limiter{Rate: rate, Burst: 5 * rate, Streams: 2000}
}

// Key is the caller an X-Forwarded-For header names: the last address, the one
// our own proxy added. IPv6 callers count by /64, which one household has.
func Key(forwardedFor string) string {
	last := strings.TrimSpace(forwardedFor[strings.LastIndexByte(forwardedFor, ',')+1:])
	ip, err := netip.ParseAddr(last)
	if err != nil {
		return last
	}
	if ip = ip.Unmap(); ip.Is6() {
		p, _ := ip.WithZone("").Prefix(64)
		return p.String()
	}
	return ip.String()
}

// get returns the caller, refilled. Callers hold l.mu.
func (l *Limiter) get(key string) *caller {
	now := time.Now()
	if l.now != nil {
		now = l.now()
	}
	if now.Sub(l.swept) > time.Minute {
		l.swept = now
		for k, c := range l.m {
			// Full again: the same as a caller never seen.
			if c.streams == 0 && c.tokens+now.Sub(c.seen).Seconds()*l.Rate >= l.Burst {
				delete(l.m, k)
			}
		}
	}
	c := l.m[key]
	if c == nil {
		if l.m == nil {
			l.m = map[string]*caller{}
		}
		c = &caller{tokens: l.Burst, seen: now}
		l.m[key] = c
	}
	c.tokens = min(l.Burst, c.tokens+now.Sub(c.seen).Seconds()*l.Rate)
	c.seen = now
	return c
}

// Allow spends one request of key's and reports whether there was one left.
func (l *Limiter) Allow(key string) bool {
	if l == nil || l.Rate <= 0 || key == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.get(key)
	if c.tokens < 1 {
		return false
	}
	c.tokens--
	return true
}

// Open counts a stream of key's until closed is called. ok is false when it has
// too many.
func (l *Limiter) Open(key string) (closed func(), ok bool) {
	if l == nil || l.Streams <= 0 || key == "" {
		return func() {}, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.get(key)
	if c.streams >= l.Streams {
		return nil, false
	}
	c.streams++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		c.streams--
	}), true
}
