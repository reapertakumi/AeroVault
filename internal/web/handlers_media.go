package web

import (
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

// The release image is FROM scratch: there is no /etc/mime.types, so Go only
// knows a handful of types. Without these, videos would be served as
// application/octet-stream and some browsers refuse to play them.
func init() {
	for ext, typ := range map[string]string{
		".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/mp4", // H.264 .mov plays everywhere as mp4
		".webm": "video/webm", ".mkv": "video/x-matroska", ".ogv": "video/ogg", ".3gp": "video/3gpp",
		".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac",
		".wav": "audio/wav", ".ogg": "audio/ogg", ".opus": "audio/ogg",
		".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif",
		".webp": "image/webp", ".avif": "image/avif", ".bmp": "image/bmp",
		".heic": "image/heic", ".heif": "image/heif",
		".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8",
		".log": "text/plain; charset=utf-8", ".csv": "text/csv; charset=utf-8",
		".pdf": "application/pdf", ".zip": "application/zip", ".json": "application/json",
		".vtt": "text/vtt; charset=utf-8", ".srt": "text/plain; charset=utf-8",
	} {
		mime.AddExtensionType(ext, typ)
	}
}

// statRel resolves ?path= and stats it.
func (s *Server) statRel(w http.ResponseWriter, r *http.Request) (rel, abs string, fi os.FileInfo, ok bool) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	rel, err := files.CleanRel(r.URL.Query().Get("path"))
	if err == nil {
		abs, err = files.Resolve(root, rel)
	}
	if err == nil {
		fi, err = os.Stat(abs)
	}
	if err == nil && fi.IsDir() {
		err = fs.ErrNotExist
	}
	if err != nil {
		fileErr(w, err)
		return "", "", nil, false
	}
	return rel, abs, fi, true
}

// handleThumb serves a cached JPEG thumbnail (?s=preview for the big one).
// The client adds &v=<mtime>, so the response can be cached for good.
func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	rel, abs, fi, ok := s.statRel(w, r)
	if !ok {
		return
	}
	box := thumbs.Thumb
	if r.URL.Query().Get("s") == "preview" {
		box = thumbs.Preview
	}
	p, err := s.Thumbs.Get(userFrom(r).ID, rel, abs, fi, box)
	switch {
	case errors.Is(err, thumbs.ErrUnsupported), errors.Is(err, thumbs.ErrNoPoster):
		w.Header().Set("Cache-Control", "no-store")
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	case err != nil:
		fileErr(w, err)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// handleSize: GET /api/size?path= -> {"w":4032,"h":3024}. The viewer opens a
// picture at its final size before the picture itself has loaded.
func (s *Server) handleSize(w http.ResponseWriter, r *http.Request) {
	_, abs, _, ok := s.statRel(w, r)
	if !ok {
		return
	}
	pw, ph, err := thumbs.Size(abs)
	switch {
	case errors.Is(err, thumbs.ErrUnsupported):
		jsonErr(w, http.StatusNotFound, err.Error())
	case err != nil:
		fileErr(w, err)
	default:
		w.Header().Set("Cache-Control", "private, max-age=86400")
		writeJSON(w, http.StatusOK, map[string]int{"w": pw, "h": ph})
	}
}

// handlePoster stores a JPEG frame the browser captured from a video.
func (s *Server) handlePoster(w http.ResponseWriter, r *http.Request) {
	rel, _, fi, ok := s.statRel(w, r)
	if !ok {
		return
	}
	if err := s.Thumbs.Store(userFrom(r).ID, rel, fi, r.Body); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type found struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	Kind    string `json:"kind,omitempty"`
	Starred bool   `json:"starred,omitempty"`
	added   int64  // see addedTime
}

// walkUser visits every entry in the user's tree, skipping dot-files (macOS
// leaves ._* and .DS_Store behind over WebDAV). visit returns false to stop.
func (s *Server) walkUser(w http.ResponseWriter, r *http.Request, visit func(found) bool) bool {
	root, ok := s.userRoot(w, r)
	if !ok {
		return false
	}
	root = filepath.Clean(root)
	stop := errors.New("stop")
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if r.Context().Err() != nil {
			return stop
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		f := found{Path: "/" + filepath.ToSlash(rel), Name: d.Name(), IsDir: d.IsDir(), MTime: info.ModTime().Unix()}
		if !d.IsDir() {
			f.Size = info.Size()
			f.Kind = thumbs.Kind(d.Name())
			f.added = addedTime(info)
		}
		if !visit(f) {
			return stop
		}
		return nil
	})
	return true
}

const maxMedia = 50000

// handleMedia lists every photo and video, newest first, for the gallery.
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	out := []found{}
	truncated := false
	stars, _ := s.Styles.Starred(userFrom(r).ID)
	if !s.walkUser(w, r, func(f found) bool {
		if f.Kind == "image" || f.Kind == "video" {
			if len(out) >= maxMedia {
				truncated = true
				return false
			}
			f.Starred = stars[f.Path].Starred
			out = append(out, f)
		}
		return true
	}) {
		return
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MTime > out[j].MTime })
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "truncated": truncated})
}

// handleSearch finds files and folders whose name contains ?q= (any case).
// handleSearch: q (words), type, from/to (unix seconds), min/max (bytes),
// in (folder), content=1 (look inside documents), sort.
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	num := func(k string) int64 { n, _ := strconv.ParseInt(v.Get(k), 10, 64); return max(n, 0) }
	o := files.SearchOptions{
		Query: v.Get("q"), Type: v.Get("type"), From: num("from"), To: num("to"),
		MinSize: num("min"), MaxSize: num("max"), In: v.Get("in"), Content: v.Get("content") == "1", Sort: v.Get("sort"),
		UserID: userFrom(r).ID,
	}
	if o.In == "" {
		o.In = "/"
	}
	res, err := s.Files.Search(r.Context(), root, o)
	if err != nil {
		fileErr(w, err)
		return
	}
	type item struct {
		files.Hit
		Kind    string `json:"kind,omitempty"`
		Starred bool   `json:"starred,omitempty"`
	}
	stars, _ := s.Styles.Starred(o.UserID)
	items := make([]item, len(res.Hits))
	for i, h := range res.Hits {
		items[i] = item{Hit: h, Starred: stars[h.Path].Starred}
		if !h.IsDir {
			items[i].Kind = thumbs.Kind(h.Name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": res.Total, "truncated": res.Truncated,
		"contentPartial": res.ContentPartial, "contentScanned": res.ContentScanned, "contentKinds": files.SearchContentKinds,
	})
}

// setMTime applies the browser's File.lastModified (?mtime=, in ms) so photos
// keep their real dates instead of the upload time.
func setMTime(r *http.Request, abs string) {
	ms, err := strconv.ParseInt(r.URL.Query().Get("mtime"), 10, 64)
	if err != nil || ms <= 0 {
		return
	}
	t := time.UnixMilli(ms)
	if t.After(time.Now().Add(24 * time.Hour)) {
		return
	}
	os.Chtimes(abs, time.Now(), t)
}
