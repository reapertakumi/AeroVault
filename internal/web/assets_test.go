package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestAssetsCompressedAndVersioned(t *testing.T) {
	h := newHarness(t)
	r := h.do("GET", "/", "", map[string]string{"Accept-Encoding": "gzip"})
	if r.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("page not gzipped: %v", r.Header)
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(zr)
	r.Body.Close()
	m := regexp.MustCompile(`src="(/assets/app\.js\?v=[0-9a-f]{8})"`).FindSubmatch(page)
	if m == nil {
		t.Fatal("app.js not linked with a version")
	}
	r = h.do("GET", string(m[1]), "", map[string]string{"Accept-Encoding": "gzip, deflate"})
	r.Body.Close()
	if !strings.Contains(r.Header.Get("Cache-Control"), "immutable") || r.Header.Get("Content-Encoding") != "gzip" {
		t.Errorf("versioned asset headers: %v", r.Header)
	}
	etag := r.Header.Get("ETag")
	r = h.do("GET", "/assets/app.js", "", map[string]string{"If-None-Match": etag})
	r.Body.Close()
	if r.StatusCode != http.StatusNotModified || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("revalidation: %d %v", r.StatusCode, r.Header)
	}
	r = h.do("GET", "/assets/app.js", "", nil)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.Header.Get("Content-Encoding") != "" || !strings.Contains(string(b), "use strict") {
		t.Errorf("plain asset for a client without gzip")
	}
	if r := h.do("GET", "/assets/index.html", "", nil); r.StatusCode != 404 {
		t.Errorf("pages are not served as assets: %d", r.StatusCode)
	}
}

func TestAPIGzip(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/g.txt", strings.Repeat("hello ", 100), nil).Body.Close()
	r := h.do("GET", "/api/files?path=/", "", map[string]string{"Accept-Encoding": "gzip"})
	defer r.Body.Close()
	if r.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("listing not gzipped: %v", r.Header)
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(zr)
	if !strings.Contains(string(b), `"g.txt"`) {
		t.Errorf("listing: %s", b)
	}
	c := h.do("GET", "/api/files/content?path=/g.txt", "", map[string]string{"Accept-Encoding": "gzip"})
	c.Body.Close()
	if c.Header.Get("Content-Encoding") != "" {
		t.Error("file content must not be re-encoded")
	}
}

func TestDAVListingTypesByName(t *testing.T) {
	h := newHarness(t)
	h.do("PUT", "/api/files/content?path=/d/notes.weird", "plain text", nil).Body.Close()
	h.do("PUT", "/api/files/content?path=/d/a.txt", "x", nil).Body.Close()
	req, _ := http.NewRequest("PROPFIND", h.srv.URL+"/dav/d/", nil)
	req.SetBasicAuth("alice", "alice-password")
	req.Header.Set("Depth", "1")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	body := string(b)
	if r.StatusCode != 207 || !strings.Contains(body, "application/octet-stream") || !strings.Contains(body, "text/plain") {
		t.Errorf("PROPFIND %d: %s", r.StatusCode, body)
	}
	// downloads still work
	req, _ = http.NewRequest("GET", h.srv.URL+"/dav/d/a.txt", nil)
	req.SetBasicAuth("alice", "alice-password")
	r, _ = http.DefaultClient.Do(req)
	g, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if string(g) != "x" || r.Header.Get("ETag") == "" {
		t.Errorf("GET %q etag %q", g, r.Header.Get("ETag"))
	}
}
