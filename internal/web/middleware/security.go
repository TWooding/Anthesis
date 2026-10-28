package middleware

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// SecurityHeaders adds security-related HTTP headers to every response.
// These mitigate common browser-based attacks such as clickjacking, MIME
// sniffing, and cross-site scripting.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()

		// Prevent clickjacking
		h.Set("X-Frame-Options", "DENY")

		// Prevent MIME type sniffing
		h.Set("X-Content-Type-Options", "nosniff")

		// HSTS (HTTP Strict Transport Security)
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")

		// XSS filter (legacy browsers)
		h.Set("X-XSS-Protection", "1; mode=block")

		// Restrict referrer information leakage
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")

		// Basic Content-Security-Policy: restrict to same-origin by default,
		// allow inline styles/scripts for the dashboard templates, and
		// permit CDN resources commonly used for CSS frameworks.
		h.Set("Content-Security-Policy",
			"default-src 'self'; "+
				"script-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com; "+
				"style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://fonts.googleapis.com; "+
				"font-src 'self' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://fonts.gstatic.com; "+
				"img-src 'self' data:; "+
				"connect-src 'self'")

		// Prevent caching of authenticated pages
		h.Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
		h.Set("Pragma", "no-cache")

		// Permissions-Policy: disable unused browser features
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		c.Next()
	}
}

// ---- simple in-memory sliding-window rate limiter ----

type visitor struct {
	attempts []time.Time
}

// RateLimiter holds per-IP request counters.
type RateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	limit    int           // max attempts within the window
	window   time.Duration // sliding window size
	stopCh   chan struct{} // closed by Stop to end the cleanup goroutine
}

// NewRateLimiter creates a RateLimiter that allows at most `limit` requests
// per `window` duration from the same IP address. A background goroutine
// periodically evicts stale entries to keep memory bounded.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	rl := &RateLimiter{
		visitors: make(map[string]*visitor),
		limit:    limit,
		window:   window,
		stopCh:   make(chan struct{}),
	}

	// Background cleanup every 2× window so the map doesn't grow unbounded.
	go func() {
		ticker := time.NewTicker(window * 2)
		defer ticker.Stop()
		for {
			select {
			case <-rl.stopCh:
				return
			case <-ticker.C:
				rl.cleanup()
			}
		}
	}()

	return rl
}

// Stop terminates the background cleanup goroutine. It is safe to call
// multiple times.
func (rl *RateLimiter) Stop() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.stopCh != nil {
		close(rl.stopCh)
		rl.stopCh = nil
	}
}

// Allow reports whether the given key (typically an IP) is under the limit.
func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	cutoff := now.Add(-rl.window)

	v, exists := rl.visitors[key]
	if !exists {
		v = &visitor{}
		rl.visitors[key] = v
	}

	// Slide the window: keep only recent attempts.
	recent := v.attempts[:0]
	for _, t := range v.attempts {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	v.attempts = recent

	if len(v.attempts) >= rl.limit {
		return false
	}

	v.attempts = append(v.attempts, now)
	return true
}

// cleanup removes visitors whose entries are all outside the current window.
func (rl *RateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	cutoff := time.Now().Add(-rl.window)
	for key, v := range rl.visitors {
		recent := v.attempts[:0]
		for _, t := range v.attempts {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(rl.visitors, key)
		} else {
			v.attempts = recent
		}
	}
}

// RateLimit returns Gin middleware that applies the given RateLimiter using the
// client's IP (as determined by Gin's ClientIP, which respects trusted proxies).
func RateLimit(rl *RateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()
		if !rl.Allow(ip) {
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": "Too many requests. Please try again later.",
			})
			c.Abort()
			return
		}
		c.Next()
	}
}

// MaxBodySize limits the request body to the given number of bytes.
// Requests that exceed the limit receive a 413 Payload Too Large response.
func MaxBodySize(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}
