// Rate limiting: in-memory token bucket (600/min per user, 20/min per IP on
// /auth/login) honoring Retry-After on 429 rate_limited.
//
// Redis note: when REDIS_URL is set the API logs once at startup and keeps
// this in-memory limiter. Distributed buckets (Redis Lua token bucket) are
// the documented next step when api.replicas > 1; single-node keeps zero
// external dependencies.
package httpserver

import (
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"

	"docarchive/internal/kernel"
)

// Rate limits per spec §3.3.
const (
	// DefaultPerMinute is 600/min per authenticated user (or per IP for
	// anonymous callers, which in practice is only the login path).
	DefaultPerMinute = 600
	// LoginPerMinute is 20/min per IP on /auth/login (brute-force budget).
	LoginPerMinute = 20
)

// Limiter is an in-memory token bucket registry keyed by bucket string.
// The zero value is unusable; use NewRateLimiter.
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // tokens per second
	burst   int
	now     func() time.Time
	logged  bool
	log     *slog.Logger
	redis   bool // true when REDIS_URL set: log-once note, still in-memory
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewRateLimiter builds a limiter allowing perMinute tokens per key.
func NewRateLimiter(perMinute int, log *slog.Logger, redisURL string) *Limiter {
	if perMinute <= 0 {
		perMinute = DefaultPerMinute
	}
	l := &Limiter{
		buckets: map[string]*bucket{},
		rate:    float64(perMinute) / 60.0,
		burst:   perMinute,
		now:     time.Now,
		log:     log,
		redis:   strings.TrimSpace(redisURL) != "",
	}
	return l
}

// logRedisOnce notes the Redis stub exactly once per process.
func (l *Limiter) logRedisOnce() {
	if !l.redis || l.logged {
		return
	}
	l.logged = true
	if l.log != nil {
		l.log.Warn("REDIS_URL set but rate limiting stays in-memory; distributed buckets pending multi-replica rollout")
	}
}

// Allow consumes one token for key. ok=false means rate_limited; retryAfter
// is how long until one token refills.
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	l.logRedisOnce()
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, found := l.buckets[key]
	if !found {
		b = &bucket{tokens: float64(l.burst), last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.rate
		if b.tokens > float64(l.burst) {
			b.tokens = float64(l.burst)
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	deficit := 1 - b.tokens
	return false, time.Duration(deficit / l.rate * float64(time.Second))
}

// RateLimit enforces DefaultPerMinute per caller: authenticated user id from
// the auth context when present, else client IP. Place AFTER the auth
// resolver in api.go so per-user keys apply; public paths (login) still get
// per-IP limiting here plus the stricter login limiter below.
func (l *Limiter) RateLimit() fiber.Handler {
	return func(c *fiber.Ctx) error {
		key := "ip:" + clientIP(c)
		if ac, ok := AuthFromContext(c); ok {
			key = "user:" + ac.UserID.String()
		}
		if ok, retry := l.Allow(key); !ok {
			c.Set("Retry-After", retrySeconds(retry))
			return kernel.RateLimited("rate limit exceeded")
		}
		return c.Next()
	}
}

// LoginRateLimit enforces LoginPerMinute per IP. Mount it explicitly on the
// login route BEFORE the auth resolver (login has no caller yet).
func (l *Limiter) LoginRateLimit() fiber.Handler {
	perMin := NewRateLimiter(LoginPerMinute, l.log, "")
	perMin.redis = l.redis
	return func(c *fiber.Ctx) error {
		key := "login:" + clientIP(c)
		if ok, retry := perMin.Allow(key); !ok {
			c.Set("Retry-After", retrySeconds(retry))
			return kernel.RateLimited("too many login attempts")
		}
		return c.Next()
	}
}

func clientIP(c *fiber.Ctx) string {
	if ip := strings.TrimSpace(c.Get("X-Forwarded-For")); ip != "" {
		if i := strings.Index(ip, ","); i >= 0 {
			ip = ip[:i]
		}
		if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil {
			return parsed.String()
		}
	}
	return c.IP()
}

func retrySeconds(d time.Duration) string {
	s := int(d.Seconds())
	if d > 0 && s < 1 {
		s = 1
	}
	if s < 0 {
		s = 0
	}
	return strconv.Itoa(s)
}
