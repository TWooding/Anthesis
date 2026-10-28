package middleware

import (
	"sync"
	"time"
)

const (
	// DefaultMaxLoginAttempts is the maximum failed login attempts before lockout.
	DefaultMaxLoginAttempts = 5
	// DefaultLockoutDuration is the initial lockout duration.
	DefaultLockoutDuration = 15 * time.Minute
)

// accountEntry tracks failed login attempts for a single username.
type accountEntry struct {
	failures []time.Time
	lockedAt *time.Time
	lockDur  time.Duration
}

// AccountLockout locks a key (the login handler uses username+client IP) after
// repeated failed logins, with progressive backoff. Combined with the per-IP
// RateLimiter it bounds guessing per address without letting one address lock
// a user out everywhere.
type AccountLockout struct {
	mu          sync.Mutex
	accounts    map[string]*accountEntry
	maxAttempts int
	window      time.Duration // sliding window for counting failures
	baseLockout time.Duration // initial lockout duration
	stopCh      chan struct{} // closed by Stop to end the cleanup goroutine
}

// NewAccountLockout creates a new AccountLockout tracker.
// maxAttempts is the number of failures allowed within window before the
// account is locked for baseLockout duration (progressive backoff doubles it
// on each successive lockout).
func NewAccountLockout(maxAttempts int, window, baseLockout time.Duration) *AccountLockout {
	al := &AccountLockout{
		accounts:    make(map[string]*accountEntry),
		maxAttempts: maxAttempts,
		window:      window,
		baseLockout: baseLockout,
		stopCh:      make(chan struct{}),
	}

	// Background cleanup every 2× window.
	go func() {
		ticker := time.NewTicker(window * 2)
		defer ticker.Stop()
		for {
			select {
			case <-al.stopCh:
				return
			case <-ticker.C:
				al.cleanup()
			}
		}
	}()

	return al
}

// Stop terminates the background cleanup goroutine. It is safe to call
// multiple times.
func (al *AccountLockout) Stop() {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.stopCh != nil {
		close(al.stopCh)
		al.stopCh = nil
	}
}

// IsLocked reports whether the account is currently locked out.
// If locked, it returns the remaining duration.
func (al *AccountLockout) IsLocked(username string) (bool, time.Duration) {
	al.mu.Lock()
	defer al.mu.Unlock()

	entry, exists := al.accounts[username]
	if !exists || entry.lockedAt == nil {
		return false, 0
	}

	remaining := entry.lockDur - time.Since(*entry.lockedAt)
	if remaining <= 0 {
		// Lockout has expired — apply progressive backoff for next lockout.
		entry.lockedAt = nil
		entry.lockDur *= 2
		if entry.lockDur > time.Hour {
			entry.lockDur = time.Hour
		}
		return false, 0
	}

	return true, remaining
}

// RecordFailure records a failed login attempt for the given username.
// Returns true if the account is now locked as a result.
func (al *AccountLockout) RecordFailure(username string) bool {
	al.mu.Lock()
	defer al.mu.Unlock()

	now := time.Now()
	entry, exists := al.accounts[username]
	if !exists {
		entry = &accountEntry{lockDur: al.baseLockout}
		al.accounts[username] = entry
	}

	// If already locked, still record but don't extend lock.
	if entry.lockedAt != nil {
		remaining := entry.lockDur - time.Since(*entry.lockedAt)
		if remaining > 0 {
			return true
		}
		// Lock expired; clear it but keep progressive backoff.
		entry.lockedAt = nil
	}

	// Record the failure within the sliding window.
	cutoff := now.Add(-al.window)
	recent := entry.failures[:0]
	for _, t := range entry.failures {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	entry.failures = append(recent, now)

	// Check if threshold reached.
	if len(entry.failures) >= al.maxAttempts {
		entry.lockedAt = &now
		// lockDur is the active lock duration; progressive backoff doubles it
		// on each successive lockout, capped at 1 hour.
		entry.failures = nil // reset failure window after locking
		return true
	}

	return false
}

// RecordSuccess clears all failure state for the account (called after
// successful login).
func (al *AccountLockout) RecordSuccess(username string) {
	al.mu.Lock()
	defer al.mu.Unlock()

	delete(al.accounts, username)
}

// cleanup removes stale entries.
func (al *AccountLockout) cleanup() {
	al.mu.Lock()
	defer al.mu.Unlock()

	cutoff := time.Now().Add(-al.window)
	for username, entry := range al.accounts {
		// If locked, don't evict until lock expires.
		if entry.lockedAt != nil {
			remaining := entry.lockDur - time.Since(*entry.lockedAt)
			if remaining > 0 {
				continue
			}
		}
		// Slide the window.
		recent := entry.failures[:0]
		for _, t := range entry.failures {
			if t.After(cutoff) {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 && entry.lockedAt == nil {
			delete(al.accounts, username)
		} else {
			entry.failures = recent
		}
	}
}
