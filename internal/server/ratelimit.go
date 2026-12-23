package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// bucket is a classic token bucket refilled continuously at ratePerMin/60
// tokens per second, capped at perMin tokens.
type bucket struct {
	tokens     float64
	last       time.Time
	lastSeen   time.Time
	ratePerMin int
}

func newBucket(now time.Time, perMin int) *bucket {
	return &bucket{tokens: float64(perMin), last: now, lastSeen: now, ratePerMin: perMin}
}

// allow reports whether one token can be consumed at now. A perMin of zero
// or less denies every request.
func (b *bucket) allow(now time.Time, perMin int) bool {
	if perMin <= 0 {
		return false
	}
	if b.ratePerMin != perMin {
		b.ratePerMin = perMin
		if max := float64(perMin); b.tokens > max {
			b.tokens = max
		}
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * float64(perMin) / 60.0
		if max := float64(perMin); b.tokens > max {
			b.tokens = max
		}
		b.last = now
	}
	b.lastSeen = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// rateLimiter holds in-memory token buckets for API tokens (keyed by token
// ID) and client IPs (keyed by remote host). Entries idle for more than
// staleAfter are pruned during writes so the maps stay bounded.
type rateLimiter struct {
	mu         sync.Mutex
	tokenMap   map[string]*bucket
	ipMap      map[string]*bucket
	now        func() time.Time
	staleAfter time.Duration
	maxEntries int
}

// newRateLimiter creates an empty limiter.
func newRateLimiter() *rateLimiter {
	return &rateLimiter{
		tokenMap:   make(map[string]*bucket),
		ipMap:      make(map[string]*bucket),
		now:        time.Now,
		staleAfter: 10 * time.Minute,
		maxEntries: 4096,
	}
}

func (l *rateLimiter) allow(m map[string]*bucket, key string, perMin int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := m[key]
	if !ok {
		b = newBucket(now, perMin)
		m[key] = b
	}
	allowed := b.allow(now, perMin)
	if len(m) > l.maxEntries {
		for k, v := range m {
			if now.Sub(v.lastSeen) > l.staleAfter {
				delete(m, k)
			}
		}
	}
	return allowed
}

// allowToken consumes one request from the token's per-minute bucket.
func (l *rateLimiter) allowToken(tokenID string, perMin int) bool {
	return l.allow(l.tokenMap, tokenID, perMin)
}

// allowIP consumes one request from the client IP's per-minute bucket.
func (l *rateLimiter) allowIP(ip string, perMin int) bool {
	return l.allow(l.ipMap, ip, perMin)
}

// clientIP returns the client IP for r, honoring forwarding headers only when
// the server is configured to run behind a loopback reverse proxy.
func (s *Server) clientIP(r *http.Request) string {
	return remoteIP(r, s.cfg.TrustProxy)
}

// remoteIP extracts the client IP from a request's RemoteAddr. Forwarding
// headers are only trusted when trustProxy is true and the direct peer is a
// loopback address, so a public reverse proxy on the same host can pass the
// real client address without allowing arbitrary spoofing from remote peers.
func remoteIP(r *http.Request, trustProxy bool) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if trustProxy && isLoopbackHost(host) {
		if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" {
			if ip := net.ParseIP(v); ip != nil {
				return ip.String()
			}
		}
		if v := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); v != "" {
			if ip := net.ParseIP(v); ip != nil {
				return ip.String()
			}
		}
		if raw := r.Header.Get("X-Forwarded-For"); raw != "" {
			first := strings.TrimSpace(strings.Split(raw, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return ip.String()
			}
		}
	}
	return host
}

// isLoopbackHost reports whether host names a loopback address.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
