package auth

import (
	"sync"
	"time"
)

// Limiter throttles failed logins per client key (IP). After 5 failures the
// key is locked out, with the lockout doubling up to 15 minutes.
type Limiter struct {
	mu sync.Mutex
	m  map[string]*limitEntry
}

type limitEntry struct {
	fails   int
	until   time.Time
	updated time.Time
}

func NewLimiter() *Limiter { return &Limiter{m: map[string]*limitEntry{}} }

// Allowed reports whether key may attempt a login, and if not, how long to wait.
func (l *Limiter) Allowed(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[key]
	if e == nil {
		return true, 0
	}
	if d := time.Until(e.until); d > 0 {
		return false, d
	}
	return true, 0
}

func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.m) > 10000 {
		for k, e := range l.m {
			if now.Sub(e.updated) > time.Hour {
				delete(l.m, k)
			}
		}
	}
	e := l.m[key]
	if e == nil || now.Sub(e.updated) > time.Hour {
		e = &limitEntry{}
		l.m[key] = e
	}
	e.fails++
	e.updated = now
	if e.fails >= 5 {
		d := time.Minute << min(e.fails-5, 4) // 1,2,4,8,16 -> capped below
		if d > 15*time.Minute {
			d = 15 * time.Minute
		}
		e.until = now.Add(d)
	}
}

func (l *Limiter) Success(key string) {
	l.mu.Lock()
	delete(l.m, key)
	l.mu.Unlock()
}
