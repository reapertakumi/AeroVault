// Package dav serves each user's files over WebDAV at /dav/.
package dav

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"

	"golang.org/x/net/webdav"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/guard"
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
	// Activity, if set, is told about each change (for the activity log).
	Activity func(userID int64, r *http.Request, action, path, to string, size int64)
	// Guard, if set, stops a client that wrecks many files (ransomware).
	Guard *guard.Guard
	// Moved, if set, is told about each item moved or renamed.
	Moved func(userID int64, from, to string)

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
	user, pass, ok := r.BasicAuth()
	allowed, _ := h.Limiter.Allowed(ip)
	// A device with a stale password locks out everyone behind the same
	// address (behind Docker that can be the whole home). App passwords are
	// random and too long to guess, so a right one still gets in.
	if !allowed && !(ok && h.Store.IsAppPassword(user, pass, ip)) {
		http.Error(w, "too many failed logins, try later", http.StatusTooManyRequests)
		return
	}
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
	if allowed { // an app password must not lift a lockout
		h.Limiter.Success(ip)
	}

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
	destructive := false // for the ransomware guard
	if h.Guard != nil {
		switch r.Method {
		case http.MethodPut, http.MethodDelete, "MOVE", "COPY", "MKCOL", "PROPPATCH", "LOCK":
			if h.Guard.Blocked(u.ID, ip, r.UserAgent()) {
				http.Error(w, "AeroVault stopped this device from changing files because it deleted or overwrote a great many of them. If that was you, allow it again in Settings > Security.", http.StatusLocked)
				return
			}
		}
		switch r.Method {
		case http.MethodDelete:
			destructive = true
		case http.MethodPut:
			if abs, err := files.Resolve(root, strings.TrimPrefix(r.URL.Path, Prefix)); err == nil {
				if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
					destructive = true
				}
			}
		case "MOVE":
			if d, err := url.Parse(r.Header.Get("Destination")); err == nil && path.Ext(d.Path) != path.Ext(r.URL.Path) && path.Ext(r.URL.Path) != "" {
				destructive = true
			}
		}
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
	if r.Method == "PROPFIND" {
		r = r.WithContext(context.WithValue(r.Context(), listingKey{}, true))
	}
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

	if destructive && sw.status >= 200 && sw.status < 300 {
		h.Guard.Note(u.ID, ip, r.UserAgent(), auth.DeviceName(r.UserAgent()))
	}

	if r.Method == http.MethodPut && h.Written != nil && (sw.status == http.StatusCreated || sw.status == http.StatusNoContent) {
		rel := strings.TrimPrefix(r.URL.Path, Prefix)
		if abs, err := files.Resolve(root, rel); err == nil {
			h.Written(u.ID, rel, abs)
		}
	}

	if h.Activity != nil && sw.status >= 200 && sw.status < 300 {
		rel := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, Prefix), "/")
		dest := ""
		if d, err := url.Parse(r.Header.Get("Destination")); err == nil {
			dest = strings.TrimSuffix(strings.TrimPrefix(d.Path, Prefix), "/")
		}
		switch r.Method {
		case http.MethodPut:
			h.Activity(u.ID, r, "upload", rel, "", max(r.ContentLength, 0))
		case http.MethodDelete:
			h.Activity(u.ID, r, "trash", rel, "", 0)
		case "MKCOL":
			h.Activity(u.ID, r, "mkdir", rel, "", 0)
		case "MOVE":
			if path.Dir(rel) == path.Dir(dest) {
				h.Activity(u.ID, r, "rename", rel, dest, 0)
			} else {
				h.Activity(u.ID, r, "move", rel, dest, 0)
			}
		case "COPY":
			h.Activity(u.ID, r, "copy", rel, dest, 0)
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
				if h.Moved != nil {
					h.Moved(u.ID, from, to)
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
	f, err := t.Dir.OpenFile(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	// Folders, and files while listing (PROPFIND), say their type by name.
	// Other files stay *os.File so downloads keep the kernel's zero-copy path.
	if ctx.Value(listingKey{}) != nil {
		return typedFile{f}, nil
	}
	if fi, err := f.Stat(); err == nil && fi.IsDir() {
		return typedFile{f}, nil
	}
	return f, nil
}

func (t vaultFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	fi, err := t.Dir.Stat(ctx, name)
	if err != nil {
		return nil, err
	}
	return typedInfo{fi}, nil
}

type listingKey struct{}

// typedInfo tells WebDAV listings a file's type from its name. Without it
// the library opens every file of a folder (to sniff its first bytes) each
// time Windows Explorer or Finder lists the folder.
type typedInfo struct{ os.FileInfo }

func (fi typedInfo) ContentType(ctx context.Context) (string, error) {
	if fi.IsDir() {
		return "httpd/unix-directory", nil
	}
	if t := mime.TypeByExtension(path.Ext(fi.Name())); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

type typedFile struct{ webdav.File }

func (f typedFile) Readdir(n int) ([]os.FileInfo, error) {
	list, err := f.File.Readdir(n)
	for i := range list {
		list[i] = typedInfo{list[i]}
	}
	return list, err
}

func (f typedFile) Stat() (os.FileInfo, error) {
	fi, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	return typedInfo{fi}, nil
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
