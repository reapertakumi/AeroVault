// Package dav serves each user's files over WebDAV at /dav/.
package dav

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"golang.org/x/net/webdav"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
)

const Prefix = "/dav"

type Handler struct {
	Store    *auth.Store
	Files    *files.Service
	Trash    *files.Trash
	Styles   *files.Styles
	Versions *files.Versions
	Limiter  *auth.Limiter
	ClientIP func(*http.Request) string
	// Written, if set, is told about each file a PUT wrote.
	Written func(userID int64, rel, abs string)

	mu    sync.Mutex
	locks map[int64]webdav.LockSystem
}

func (h *Handler) lockSystem(userID int64) webdav.LockSystem {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.locks == nil {
		h.locks = map[int64]webdav.LockSystem{}
	}
	ls, ok := h.locks[userID]
	if !ok {
		ls = webdav.NewMemLS()
		h.locks[userID] = ls
	}
	return ls
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := h.ClientIP(r)
	if ok, _ := h.Limiter.Allowed(ip); !ok {
		http.Error(w, "too many failed logins, try later", http.StatusTooManyRequests)
		return
	}
	user, pass, ok := r.BasicAuth()
	if !ok {
		unauthorized(w)
		return
	}
	u, err := h.Store.AuthenticateBasic(user, pass, auth.Client{IP: ip, UserAgent: r.UserAgent()})
	if err != nil {
		h.Limiter.Fail(ip)
		unauthorized(w)
		return
	}
	h.Limiter.Success(ip)

	root, err := h.Files.UserRoot(u.ID)
	if err != nil {
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodPut && u.QuotaBytes > 0 {
		if err := h.Files.CheckQuota(u.ID, u.QuotaBytes, max(r.ContentLength, 0)); err != nil {
			http.Error(w, "quota exceeded", http.StatusInsufficientStorage)
			return
		}
	}
	switch r.Method {
	case http.MethodPut, http.MethodDelete, "MOVE", "COPY":
		defer h.Files.InvalidateUsage(u.ID)
	}
	fsys := vaultFS{Dir: webdav.Dir(root), trash: h.Trash, versions: h.Versions, userID: u.ID, root: root}

	// Apps that save by writing a temp file and moving it over the original
	// would otherwise send the original to the trash: keep it as a version.
	if (r.Method == "MOVE" || r.Method == "COPY") && h.Versions != nil && r.Header.Get("Overwrite") != "F" {
		if d, err := url.Parse(r.Header.Get("Destination")); err == nil && strings.HasPrefix(d.Path, Prefix+"/") {
			if err := h.Versions.Archive(u.ID, root, strings.TrimPrefix(d.Path, Prefix), false); err != nil {
				log.Printf("webdav: keep version of %s: %v", d.Path, err)
			}
		}
	}
	sw := &statusWriter{ResponseWriter: w}
	(&webdav.Handler{
		Prefix:     Prefix,
		FileSystem: fsys,
		LockSystem: h.lockSystem(u.ID),
		Logger: func(r *http.Request, err error) {
			if err != nil && r.Method != "PROPFIND" {
				log.Printf("webdav %s %s: %v", r.Method, r.URL.Path, err)
			}
		},
	}).ServeHTTP(sw, r)

	if r.Method == http.MethodPut && h.Written != nil && (sw.status == http.StatusCreated || sw.status == http.StatusNoContent) {
		rel := strings.TrimPrefix(r.URL.Path, Prefix)
		if abs, err := files.Resolve(root, rel); err == nil {
			h.Written(u.ID, rel, abs)
		}
	}

	// A folder moved or renamed over WebDAV keeps its color and icon, and
	// files keep their versions.
	if r.Method == "MOVE" && (sw.status == http.StatusCreated || sw.status == http.StatusNoContent) {
		if d, err := url.Parse(r.Header.Get("Destination")); err == nil {
			from := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, Prefix), "/")
			to := strings.TrimSuffix(strings.TrimPrefix(d.Path, Prefix), "/")
			if from != "" && to != "" {
				if h.Styles != nil {
					h.Styles.Move(u.ID, from, to)
				}
				if h.Versions != nil {
					h.Versions.Move(u.ID, from, to)
				}
			}
		}
	}
}

// vaultFS is webdav.Dir, except that deleting puts things in the trash and
// overwriting a file keeps the old content as a version. The junk files
// macOS and Windows scatter around are deleted outright.
type vaultFS struct {
	webdav.Dir
	trash    *files.Trash
	versions *files.Versions
	userID   int64
	root     string
}

// OpenFile: a PUT opens the file with O_TRUNC and writes into it, so move the
// old content away first.
func (t vaultFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag&os.O_TRUNC != 0 && t.versions != nil {
		if err := t.versions.Archive(t.userID, t.root, name, false); err != nil {
			log.Printf("webdav: keep version of %s: %v", name, err)
		}
	}
	return t.Dir.OpenFile(ctx, name, flag, perm)
}

func (t vaultFS) RemoveAll(ctx context.Context, name string) error {
	base := path.Base(name)
	if t.trash == nil || strings.HasPrefix(base, "._") || strings.HasPrefix(base, "~$") || base == ".DS_Store" ||
		strings.EqualFold(base, "Thumbs.db") || strings.EqualFold(base, "desktop.ini") {
		return t.Dir.RemoveAll(ctx, name)
	}
	if _, err := t.trash.Move(t.userID, t.root, name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return os.ErrNotExist
		}
		return err
	}
	return nil
}

// statusWriter remembers the response status.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="AeroVault", charset="UTF-8"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// RootOptions answers OPTIONS on paths outside /dav/ (Windows probes "/").
func RootOptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("DAV", "1, 2")
	w.Header().Set("MS-Author-Via", "DAV")
	w.Header().Set("Allow", "OPTIONS, GET, HEAD, PROPFIND")
	w.WriteHeader(http.StatusOK)
}
