package web

import (
	"net/http"
	"runtime/debug"
	"sync"
	"time"
)

// idleTrim hands memory back to the system once AeroVault goes quiet.
//
// Go keeps freed heap around and returns it to the OS only gradually, so
// after a big search or a burst of photo previews the Pi would show the peak
// for minutes. When no request has been running for a few seconds after
// busy work, a forced collection returns it at once. It costs a few
// milliseconds and runs at most every 30 seconds.
type idleTrim struct {
	mu       sync.Mutex
	inflight int
	dirty    bool // requests ran since the last trim
	timer    *time.Timer
	last     time.Time
	quiet    time.Duration
	every    time.Duration
	free     func()
}

func newIdleTrim() *idleTrim {
	return &idleTrim{quiet: 3 * time.Second, every: 30 * time.Second, free: debug.FreeOSMemory}
}

func (t *idleTrim) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.begin()
		defer t.end()
		h.ServeHTTP(w, r)
	})
}

func (t *idleTrim) begin() {
	t.mu.Lock()
	t.inflight++
	t.dirty = true
	if t.timer != nil {
		t.timer.Stop()
	}
	t.mu.Unlock()
}

func (t *idleTrim) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inflight--
	if t.inflight > 0 {
		return
	}
	wait := t.quiet
	if d := t.every - time.Since(t.last); d > wait {
		wait = d
	}
	if t.timer == nil {
		t.timer = time.AfterFunc(wait, t.fire)
	} else {
		t.timer.Reset(wait)
	}
}

func (t *idleTrim) fire() {
	t.mu.Lock()
	if t.inflight > 0 || !t.dirty {
		t.mu.Unlock()
		return
	}
	t.dirty = false
	t.last = time.Now()
	t.mu.Unlock()
	t.free()
}
