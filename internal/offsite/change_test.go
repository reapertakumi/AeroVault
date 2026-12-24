package offsite

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/db"
)

// memS3 is a storage server that keeps objects in memory.
type memS3 struct {
	sync.Mutex
	obj  map[string][]byte
	fail int // refuse uploads after this many (0: never)
}

func (m *memS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	m.Lock()
	defer m.Unlock()
	switch r.Method {
	case "PUT":
		if m.fail > 0 {
			if m.fail--; m.fail == 0 {
				m.fail = -1
			}
		} else if m.fail < 0 {
			w.WriteHeader(500)
			return
		}
		m.obj[r.URL.Path] = b
	case "DELETE":
		delete(m.obj, r.URL.Path)
		w.WriteHeader(204)
	case "GET":
		if strings.Contains(r.URL.RawQuery, "max-keys") {
			return
		}
		b, ok := m.obj[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write(b)
	}
}

func setup(t *testing.T) (*Service, *memS3, Config, string) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	m := &memS3{obj: map[string][]byte{}}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	snap := filepath.Join(dir, "snap")
	os.MkdirAll(filepath.Join(snap, "files", "1"), 0o755)
	for i := range 3 {
		os.WriteFile(filepath.Join(snap, "files", "1", fmt.Sprint(i)), []byte(fmt.Sprint("file ", i)), 0o644)
	}
	os.WriteFile(filepath.Join(snap, "aerovault.db"), []byte("db"), 0o644)
	s := New(d, dir)
	c := Config{Enabled: true, Endpoint: srv.URL, Bucket: "one", AccessKey: "k", SecretKey: "s", Prefix: "p", Passphrase: "first passphrase"}
	if err := s.Set(c); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	return s, m, c, snap
}

func restores(t *testing.T, c Config) {
	t.Helper()
	out := t.TempDir()
	if err := Restore(context.Background(), c, out, nil); err != nil {
		t.Fatal("restore:", err)
	}
	for i := range 3 {
		if b, _ := os.ReadFile(filepath.Join(out, "files", "1", fmt.Sprint(i))); string(b) != fmt.Sprint("file ", i) {
			t.Fatalf("file %d: %q", i, b)
		}
	}
}

func TestAnotherBucketGetsEverything(t *testing.T) {
	s, _, c, snap := setup(t)
	restores(t, c)
	c.Bucket = "two"
	if err := s.Set(c); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	restores(t, c)
	c.Bucket = "one" // and back: the old copy still counts
	s.Set(c)
	if err := s.Sync(context.Background(), snap); err != nil || s.Status().Uploaded != 0 {
		t.Fatal(err, s.Status())
	}
	restores(t, c)
}

func TestNewPassphrase(t *testing.T) {
	s, m, c, snap := setup(t)
	before := len(m.obj)
	old := c
	c.Passphrase = "second passphrase"
	s.Set(c)
	if err := s.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	restores(t, old) // the old copy works until the new one is complete
	m.fail = 2
	if s.Sync(context.Background(), snap) == nil {
		t.Fatal("cut off run reported success")
	}
	m.fail = 0
	restores(t, old)
	c.Passphrase = "third passphrase." // changed again before it was done
	s.Set(c)
	if err := s.Sync(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	restores(t, c)
	if err := s.Sync(context.Background(), snap); err != nil || s.Status().Uploaded != 0 {
		t.Fatal(err, s.Status())
	}
	if n := len(m.obj); n > before+2 { // the two files of the cut off run may stay
		t.Fatalf("%d objects, %d before", n, before)
	}
	if err := Restore(context.Background(), old, t.TempDir(), nil); err == nil {
		t.Fatal("old passphrase still opens the copy")
	}
}

func TestStall(t *testing.T) {
	stallAfter = 200 * time.Millisecond
	defer func() { stallAfter = 5 * time.Minute }()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	cl, _ := newS3(Config{Endpoint: srv.URL, Bucket: "b"})
	if _, err := cl.get(context.Background(), "x"); err != errStalled {
		t.Fatal(err)
	}
}
