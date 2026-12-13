package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// asset is a static file kept in memory, gzipped once when it is worth it.
type asset struct {
	body, gz []byte
	ctype    string
	etag     string
}

// assetStore serves the embedded web app. Pages link assets as
// /assets/app.js?v=<hash>: those are cached for good, and a new version has a
// new link. Everything else carries an ETag and is checked on each use (a
// cheap 304 when nothing changed).
type assetStore struct {
	files map[string]*asset // by path without the leading slash
}

var assetRef = regexp.MustCompile(`(href|src)="/assets/([^"?#]+)"`)

func newAssetStore(static fs.FS) *assetStore {
	st := &assetStore{files: map[string]*asset{}}
	fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(static, p)
		if err != nil {
			return nil
		}
		st.files[p] = newAsset(p, b)
		return nil
	})
	// pages point at the current version of each asset
	for name, a := range st.files {
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		b := assetRef.ReplaceAllFunc(a.body, func(m []byte) []byte {
			sub := assetRef.FindSubmatch(m)
			if ref, ok := st.files[string(sub[2])]; ok {
				return []byte(string(sub[1]) + `="/assets/` + string(sub[2]) + `?v=` + ref.etag[1:9] + `"`)
			}
			return m
		})
		st.files[name] = newAsset(name, b)
	}
	return st
}

func newAsset(name string, b []byte) *asset {
	sum := sha256.Sum256(b)
	a := &asset{body: b, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
	a.ctype = mime.TypeByExtension(path.Ext(name))
	if a.ctype == "" {
		a.ctype = "application/octet-stream"
	}
	if len(b) > 512 && compressible(a.ctype) {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		zw.Write(b)
		zw.Close()
		if buf.Len() < len(b)*9/10 {
			a.gz = buf.Bytes()
		}
	}
	return a
}

func compressible(ctype string) bool {
	return strings.HasPrefix(ctype, "text/") || strings.Contains(ctype, "javascript") ||
		strings.Contains(ctype, "json") || strings.Contains(ctype, "svg")
}

// serve writes the asset, compressed if the browser takes gzip.
func (a *asset) serve(w http.ResponseWriter, r *http.Request, cache string) {
	h := w.Header()
	h.Set("Content-Type", a.ctype)
	h.Set("Cache-Control", cache)
	h.Set("ETag", a.etag)
	h.Add("Vary", "Accept-Encoding")
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, a.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	body := a.body
	if a.gz != nil && acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		body = a.gz
	}
	if r.Method == http.MethodHead {
		return
	}
	w.Write(body)
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(enc) == "gzip" && !strings.Contains(strings.ReplaceAll(q, " ", ""), "q=0") {
			return true
		}
	}
	return false
}

// handler serves GET /assets/...
func (st *assetStore) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := st.files[strings.TrimPrefix(r.URL.Path, "/assets/")]
		if !ok || strings.HasSuffix(r.URL.Path, ".html") {
			http.NotFound(w, r)
			return
		}
		cache := "no-cache"
		if v := r.URL.Query().Get("v"); v != "" && v == a.etag[1:9] {
			cache = "public, max-age=31536000, immutable"
		}
		a.serve(w, r, cache)
	})
}

// gzipJSON compresses JSON answers of the API (folder listings, search,
// trees for checks) for browsers that take gzip. File content is left alone.
func gzipJSON(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || !acceptsGzip(r) {
			h.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.close()
		h.ServeHTTP(gw, r)
	})
}

type gzipWriter struct {
	http.ResponseWriter
	zw      *gzip.Writer
	decided bool
}

func (g *gzipWriter) decide() {
	if g.decided {
		return
	}
	g.decided = true
	hd := g.Header()
	if strings.HasPrefix(hd.Get("Content-Type"), "application/json") && hd.Get("Content-Encoding") == "" {
		hd.Set("Content-Encoding", "gzip")
		hd.Add("Vary", "Accept-Encoding")
		hd.Del("Content-Length")
		g.zw, _ = gzip.NewWriterLevel(g.ResponseWriter, gzip.BestSpeed)
	}
}

func (g *gzipWriter) WriteHeader(code int) {
	g.decide()
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	g.decide()
	if g.zw != nil {
		return g.zw.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipWriter) close() {
	if g.zw != nil {
		g.zw.Close()
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (g *gzipWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }
