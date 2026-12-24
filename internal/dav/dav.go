// Package dav serves each user's files over WebDAV at /dav/.
package dav

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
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
	if r.Method == http.MethodPut {
		b := &putBody{ReadCloser: r.Body, left: -1}
		if u.QuotaBytes > 0 {
			if err := h.Files.CheckQuota(u.ID, u.QuotaBytes, max(r.ContentLength, 0)); err != nil {
				http.Error(w, "quota exceeded", http.StatusInsufficientStorage)
				return
			}
			if r.ContentLength < 0 { // size not told: stop when the space runs out
				used, err := h.Files.Usage(u.ID)
				if err != nil {
					http.Error(w, "storage error", http.StatusInternalServerError)
					return
				}
				b.left = max(u.QuotaBytes-used, 0)
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), putKey{}, b))
		r.Body = b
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
	fsys := vaultFS{Dir: webdav.Dir(root), files: h.Files, trash: h.Trash, versions: h.Versions, userID: u.ID, root: root}

	if r.Method == "MOVE" || r.Method == "COPY" {
		// The library clears the destination before it looks at the source, so
		// a request that cannot work would take the file there away.
		src := strings.TrimPrefix(r.URL.Path, Prefix)
		from, err := files.Resolve(root, src)
		var fi os.FileInfo
		if err == nil {
			fi, err = os.Lstat(from)
		}
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if d, err := url.Parse(r.Header.Get("Destination")); err == nil && strings.HasPrefix(d.Path, Prefix+"/") {
			to, err := files.Resolve(root, strings.TrimPrefix(d.Path, Prefix))
			if err != nil || inside(from, to) || inside(to, from) {
				http.Error(w, "cannot put a folder into itself", http.StatusForbidden)
				return
			}
			if fi, err := os.Stat(filepath.Dir(to)); err != nil || !fi.IsDir() {
				http.Error(w, "the destination folder does not exist", http.StatusConflict)
				return
			}
		}
		// Apps that save by writing a temp file and moving it over the original
		// would otherwise send the original to the trash: keep it as a version.
		if h.Versions != nil && fi.Mode().IsRegular() {
			r = r.WithContext(context.WithValue(r.Context(), replaceKey{}, r.Method))
		}
		if r.Header.Get("Overwrite") == "" { // the default, which the library does not know for MOVE
			r.Header.Set("Overwrite", "T")
		}
	}
	sw := &statusWriter{ResponseWriter: w}
	sw.put, _ = r.Context().Value(putKey{}).(*putBody)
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
	files    *files.Service
	trash    *files.Trash
	versions *files.Versions
	userID   int64
	root     string
}

type (
	putKey     struct{} // the *putBody of a PUT
	replaceKey struct{} // the method, when a MOVE or COPY puts a file somewhere
)

// inside reports whether p is somewhere below dir.
func inside(p, dir string) bool { return strings.HasPrefix(p, dir+string(filepath.Separator)) }

var errFull = errors.New("quota exceeded")

// putBody notices when an upload was cut off, or grows past the space left
// (left is -1 when there is no limit).
type putBody struct {
	io.ReadCloser
	left int64
	err  error
	done bool
}

func (b *putBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.left >= 0 {
		if b.left -= int64(n); b.left < 0 {
			b.left, err = 0, errFull
		}
	}
	switch err {
	case nil:
	case io.EOF:
		b.done = true
	default:
		b.err = err
	}
	return n, err
}

// newFile is a file being written. It takes its place, with the old content
// kept as a version, when it is closed after a complete upload; one that was
// cut off never shows up.
type newFile struct {
	*os.File
	t    vaultFS
	name string
	body *putBody
	err  error
}

func (f *newFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	if err != nil {
		f.err = err
	}
	return n, err
}

// ReadFrom hides os.File's, which would skip Write.
func (f *newFile) ReadFrom(r io.Reader) (int64, error) {
	return io.CopyBuffer(struct{ io.Writer }{f}, struct{ io.Reader }{r}, make([]byte, 256<<10))
}

func (f *newFile) Close() error {
	err := f.File.Close()
	if f.err != nil {
		err = f.err
	}
	if err == nil && f.body != nil && (f.body.err != nil || !f.body.done) {
		err = errors.New("upload cut off")
		if f.body.err != nil {
			err = f.body.err
		}
	}
	if err == nil {
		os.Chmod(f.File.Name(), 0o640)
		err = f.t.files.Place(f.t.userID, f.t.root, f.name, f.File.Name(), true)
	}
	if err != nil {
		os.Remove(f.File.Name())
	}
	return err
}

func (t vaultFS) create(ctx context.Context, name string) (webdav.File, error) {
	abs, err := files.Resolve(t.root, name)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Stat(filepath.Dir(abs)); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, os.ErrNotExist
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		return nil, os.ErrExist
	}
	f, err := os.CreateTemp(t.files.TmpDir(), "dav-*")
	if err != nil {
		return nil, err
	}
	b, _ := ctx.Value(putKey{}).(*putBody)
	return &newFile{File: f, t: t, name: name, body: b}, nil
}

// OpenFile: PUT, COPY and LOCK open a file to write with O_TRUNC.
func (t vaultFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	if flag&os.O_TRUNC != 0 {
		return t.create(ctx, name)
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
	// A file that another one is about to replace stays until that happens, so
	// it is never gone when the MOVE or COPY fails; its content is kept as a
	// version (for COPY by newFile). Without versions it goes to the trash.
	if m, _ := ctx.Value(replaceKey{}).(string); m != "" && t.versions.Retention(t.userID).Mode != files.ModeOff {
		if fi, err := t.Dir.Stat(ctx, name); err == nil && fi.Mode().IsRegular() {
			if m == "MOVE" {
				return t.versions.Archive(t.userID, t.root, name, true)
			}
			return nil
		}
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
	put    *putBody
}

func (w *statusWriter) WriteHeader(code int) {
	if w.put != nil && w.put.err == errFull {
		code = http.StatusInsufficientStorage
	}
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
