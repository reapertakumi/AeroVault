package web

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestIdleTrim(t *testing.T) {
	var n atomic.Int32
	tr := &idleTrim{quiet: 30 * time.Millisecond, every: 100 * time.Millisecond, free: func() { n.Add(1) }}
	slow := tr.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(60 * time.Millisecond) }))
	fast := tr.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	done := make(chan bool)
	go func() { slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)); done <- true }()
	time.Sleep(10 * time.Millisecond)
	fast.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	time.Sleep(40 * time.Millisecond)
	if n.Load() != 0 {
		t.Fatal("trimmed while a request was still running")
	}
	<-done
	time.Sleep(60 * time.Millisecond)
	if n.Load() != 1 {
		t.Fatalf("trims after going quiet = %d, want 1", n.Load())
	}
	time.Sleep(150 * time.Millisecond)
	if n.Load() != 1 {
		t.Fatal("trimmed again with no new requests")
	}
	fast.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	time.Sleep(160 * time.Millisecond)
	if n.Load() != 2 {
		t.Fatalf("trims = %d, want 2", n.Load())
	}
}
