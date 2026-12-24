package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/alerts"
	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/autosort"
	"github.com/reapertakumi/aerovault/internal/backup"
	"github.com/reapertakumi/aerovault/internal/branding"
	"github.com/reapertakumi/aerovault/internal/config"
	"github.com/reapertakumi/aerovault/internal/db"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
	"github.com/reapertakumi/aerovault/internal/health"
	"github.com/reapertakumi/aerovault/internal/offsite"
	"github.com/reapertakumi/aerovault/internal/photos"
	"github.com/reapertakumi/aerovault/internal/shares"
	"github.com/reapertakumi/aerovault/internal/tags"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

type harness struct {
	s      *Server
	t      *testing.T
	srv    *httptest.Server
	client *http.Client
	data   string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "aerovault.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	store := auth.NewStore(database)
	if _, err := store.CreateUser("alice", "alice-password", true, 0); err != nil {
		t.Fatal(err)
	}
	fsvc, err := files.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	tsvc, err := thumbs.New(filepath.Join(dir, "thumbs"), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	styles := files.NewStyles(database)
	s := &Server{
		Cfg:   config.Config{DataDir: dir, MaxChunk: 8 << 20},
		Store: store, Files: fsvc, Uploads: files.NewUploads(fsvc), Thumbs: tsvc, Limiter: auth.NewLimiter(),
		Trash: files.NewTrash(database, fsvc, styles), Styles: styles,
		Versions: files.NewVersions(database, fsvc), Dups: files.NewDuplicates(), Health: health.New("Files", dir), Hashes: files.NewHashes(), Activity: activity.New(database), Shares: shares.New(database), Photos: photos.New(database), Tags: tags.New(database), Brand: branding.New(database), Rules: autosort.New(database), Alerts: alerts.New(database), Guard: guard.New(database), Offsite: offsite.New(database, dir),
		Backups: &backup.Manager{DB: database, FilesDir: fsvc.FilesDir(), BackupDir: filepath.Join(dir, "b"), Keep: 1},
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	h := &harness{s: s, t: t, srv: ts, client: &http.Client{Jar: jar}, data: dir}
	if r := h.do("POST", "/api/login", `{"username":"alice","password":"alice-password"}`, nil); r.StatusCode != 200 {
		t.Fatalf("login: %d", r.StatusCode)
	}
	return h
}

func (h *harness) do(method, path, body string, hdr map[string]string) *http.Response {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	req.Header.Set("X-AV", "1")
	if body != "" && strings.HasPrefix(body, "{") {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	r, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) dav(method, path string, body []byte, hdr map[string]string) *http.Response {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, bytes.NewReader(body))
	req.SetBasicAuth("alice", "alice-password")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	r.Body.Close()
	return r
}

func decode(t *testing.T, r *http.Response, v any) {
	t.Helper()
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func jpegBytes(w, h int) []byte {
	var b bytes.Buffer
	jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil)
	return b.Bytes()
}

func TestWebDAVMediaSearchThumbs(t *testing.T) {
	h := newHarness(t)

	// WebDAV: unauthenticated is refused, then MKCOL + PUT + PROPFIND work.
	req, _ := http.NewRequest("PROPFIND", h.srv.URL+"/dav/", nil)
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 401 || r.Header.Get("WWW-Authenticate") == "" {
		t.Fatalf("anonymous PROPFIND: %d", r.StatusCode)
	}
	if r := h.dav("MKCOL", "/dav/Photos/", nil, nil); r.StatusCode != 201 {
		t.Fatalf("MKCOL: %d", r.StatusCode)
	}
	if r := h.dav("PUT", "/dav/Photos/cat.jpg", jpegBytes(1200, 800), nil); r.StatusCode != 201 {
		t.Fatalf("PUT: %d", r.StatusCode)
	}
	if r := h.dav("PUT", "/dav/clip.mp4", []byte("fake video"), nil); r.StatusCode != 201 {
		t.Fatalf("PUT video: %d", r.StatusCode)
	}
	if r := h.dav("PROPFIND", "/dav/Photos/", nil, map[string]string{"Depth": "1"}); r.StatusCode != 207 {
		t.Fatalf("PROPFIND: %d", r.StatusCode)
	}
	// Windows probes the server root.
	if r := h.do("OPTIONS", "/", "", nil); r.StatusCode != 200 || r.Header.Get("DAV") == "" {
		t.Fatalf("OPTIONS /: %d %q", r.StatusCode, r.Header.Get("DAV"))
	}

	// Videos must not be served as octet-stream (the image has no mime table).
	r := h.do("GET", "/api/files/content?path=/clip.mp4", "", nil)
	r.Body.Close()
	if ct := r.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("mp4 content type %q", ct)
	}

	// Media lists photos and videos across folders.
	var media struct{ Items []found }
	decode(t, h.do("GET", "/api/media", "", nil), &media)
	if len(media.Items) != 2 {
		t.Fatalf("media: %+v", media.Items)
	}

	// Search is case-insensitive and recursive.
	var res struct{ Items []found }
	decode(t, h.do("GET", "/api/search?q=CAT", "", nil), &res)
	if len(res.Items) != 1 || res.Items[0].Path != "/Photos/cat.jpg" {
		t.Fatalf("search: %+v", res.Items)
	}

	// Thumbnail of a photo; a video has none until the browser posts a poster.
	var size struct{ W, H int }
	decode(t, h.do("GET", "/api/size?path=/Photos/cat.jpg", "", nil), &size)
	if size.W == 0 || size.H == 0 {
		t.Fatalf("size: %+v", size)
	}
	if r := h.do("GET", "/api/size?path=/Photos/none.jpg", "", nil); r.StatusCode != 404 {
		t.Fatalf("size of a missing file: %d", r.StatusCode)
	}
	r = h.do("GET", "/api/thumb?path=/Photos/cat.jpg&v=1", "", nil)
	cfg, err := jpeg.DecodeConfig(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || err != nil || cfg.Width != thumbs.Thumb {
		t.Fatalf("thumb: %d %v %d", r.StatusCode, err, cfg.Width)
	}
	if r := h.do("GET", "/api/thumb?path=/clip.mp4", "", nil); r.StatusCode != 404 {
		t.Fatalf("video thumb before poster: %d", r.StatusCode)
	}
	if r := h.do("POST", "/api/thumb?path=/clip.mp4", string(jpegBytes(320, 180)), map[string]string{"Content-Type": "image/jpeg"}); r.StatusCode != 204 {
		t.Fatalf("poster upload: %d", r.StatusCode)
	}
	if r := h.do("GET", "/api/thumb?path=/clip.mp4", "", nil); r.StatusCode != 200 {
		t.Fatalf("video thumb after poster: %d", r.StatusCode)
	}
	if r := h.do("GET", "/api/thumb?path=/../../etc/passwd", "", nil); r.StatusCode == 200 {
		t.Fatal("thumb path traversal")
	}

	// PDFs may be framed by our own viewer; pages may not.
	r = h.do("GET", "/api/files/content?path=/clip.mp4", "", nil)
	r.Body.Close()
	if r.Header.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("content XFO %q", r.Header.Get("X-Frame-Options"))
	}
	r = h.do("GET", "/api/me", "", nil)
	r.Body.Close()
	if r.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("api XFO %q", r.Header.Get("X-Frame-Options"))
	}
}

func TestUploadKeepsFileDateAndZipSelection(t *testing.T) {
	h := newHarness(t)
	payload := "hello world"
	var up struct{ ID string }
	decode(t, h.do("POST", "/api/uploads", `{"path":"/a.txt","size":11}`, nil), &up)
	if r := h.do("PUT", "/api/uploads/"+up.ID+"?offset=0", payload, nil); r.StatusCode != 204 {
		t.Fatalf("chunk: %d", r.StatusCode)
	}
	want := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	if r := h.do("POST", "/api/uploads/"+up.ID+"/finish?mtime="+itoa(want.UnixMilli()), "", nil); r.StatusCode != 200 {
		t.Fatalf("finish: %d", r.StatusCode)
	}
	fi, err := os.Stat(filepath.Join(h.data, "files", "1", "a.txt"))
	if err != nil || !fi.ModTime().Equal(want) {
		t.Fatalf("mtime: %v %v", fi.ModTime(), err)
	}

	h.do("POST", "/api/files/mkdir", `{"path":"/dir"}`, nil)
	h.do("PUT", "/api/files/content?path=/dir/b.txt", "bbb", nil)
	r := h.do("GET", "/api/files/zip?p=/a.txt&p=/dir", "", nil)
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !bytes.Contains(b, []byte("dir/b.txt")) || !bytes.Contains(b, []byte("a.txt")) {
		t.Fatalf("zip selection: %d", r.StatusCode)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
