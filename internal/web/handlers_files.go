package web

import (
	"archive/zip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"

	"github.com/reapertakumi/aerovault/internal/files"
)

// userRoot returns the logged-in user's root dir.
func (s *Server) userRoot(w http.ResponseWriter, r *http.Request) (string, bool) {
	root, err := s.Files.UserRoot(userFrom(r).ID)
	if err != nil {
		fileErr(w, err)
		return "", false
	}
	return root, true
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	p := r.URL.Query().Get("path")
	clean, err := files.CleanRel(p)
	if err != nil {
		fileErr(w, err)
		return
	}
	entries, err := s.Files.List(root, clean)
	if err != nil {
		fileErr(w, err)
		return
	}
	s.styleChildren(userFrom(r).ID, clean, entries)
	writeJSON(w, http.StatusOK, map[string]any{"path": clean, "entries": entries})
}

func contentDisposition(kind, name string) string {
	return kind + `; filename*=UTF-8''` + url.PathEscape(name)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	abs, err := files.Resolve(root, r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	serveFile(w, r, abs, r.URL.Query().Get("download") == "1")
}

// serveFile sends a file inline or as a download, with Range support.
// HTML and SVG are never shown inline on our origin.
func serveFile(w http.ResponseWriter, r *http.Request, abs string, download bool) bool {
	f, err := os.Open(abs)
	if err != nil {
		fileErr(w, err)
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		jsonErr(w, http.StatusBadRequest, "not a file")
		return false
	}
	kind := "inline"
	if download {
		kind = "attachment"
	}
	ctype := mime.TypeByExtension(filepath.Ext(fi.Name()))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	if kind == "inline" && (ctype == "text/html; charset=utf-8" || ctype == "image/svg+xml" || path.Ext(fi.Name()) == ".html" || path.Ext(fi.Name()) == ".htm") {
		ctype = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", contentDisposition(kind, fi.Name()))
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-AV-Version", fileVersion(fi)) // the editor sends it back on save
	// Not only the date: a file replaced by one with the same date is another.
	w.Header().Set("ETag", `"`+fileVersion(fi)+"-"+strconv.FormatInt(addedTime(fi), 36)+`"`)
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f) // Range, resume and "not modified"
	return true
}

// fileVersion tells two states of a file apart: its modification time to the
// nanosecond (as far as the disk keeps it) and its size.
func fileVersion(fi os.FileInfo) string {
	return strconv.FormatInt(fi.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(fi.Size(), 36)
}

// handlePut streams a whole file in a single request (good for small files).
func (s *Server) handlePut(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	// The editor sends the version of the copy it opened: refuse to save over
	// a file that changed since (saved on another device, or over WebDAV).
	if v := r.URL.Query().Get("ifVersion"); v != "" {
		if abs, err := files.Resolve(root, rel); err == nil {
			if fi, err := os.Stat(abs); err == nil && fileVersion(fi) != v {
				writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "this file was changed somewhere else since you opened it", "mtime": fi.ModTime().Unix()})
				return
			}
		}
	}
	if r.URL.Query().Get("overwrite") != "1" {
		if abs, err := files.Resolve(root, rel); err == nil {
			if _, err := os.Stat(abs); err == nil {
				fileErr(w, files.ErrExists)
				return
			}
		}
	}
	if err := s.Files.CheckQuota(u.ID, u.QuotaBytes, max(r.ContentLength, 0)+s.Uploads.PendingBytes(u.ID)); err != nil {
		fileErr(w, err)
		return
	}
	if c, err := files.CleanRel(rel); err != nil || c == "/" {
		fileErr(w, files.ErrBadPath)
		return
	}
	tmp, n, err := s.Files.Spool(r.Body)
	if err == nil {
		if err = s.Files.Place(u.ID, root, rel, tmp, r.URL.Query().Get("overwrite") == "1"); err != nil {
			os.Remove(tmp)
		}
	}
	if err != nil {
		fileErr(w, err)
		return
	}
	out := map[string]any{"bytes": n}
	if r.URL.Query().Get("ifVersion") != "" {
		s.act(r, "save", rel, "", n)
	} else {
		s.act(r, "upload", rel, "", n)
	}
	if abs, err := files.Resolve(root, rel); err == nil {
		setMTime(r, abs)
		s.written(u.ID, rel, abs)
		if fi, err := os.Stat(abs); err == nil {
			out["mtime"] = fi.ModTime().Unix()
			out["version"] = fileVersion(fi)
		}
	}
	writeJSON(w, http.StatusCreated, out)
}

type pathReq struct {
	Path string `json:"path"`
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req pathReq
	if !readJSON(w, r, &req) {
		return
	}
	if !files.ValidName(path.Base(req.Path)) {
		fileErr(w, files.ErrBadPath)
		return
	}
	if err := s.Files.Mkdir(root, req.Path); err != nil {
		fileErr(w, err)
		return
	}
	s.act(r, "mkdir", req.Path, "", 0)
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !files.ValidName(path.Base(req.To)) {
		fileErr(w, files.ErrBadPath)
		return
	}
	if err := s.Files.Move(root, req.From, req.To); err != nil {
		fileErr(w, err)
		return
	}
	s.moveStyles(userFrom(r).ID, req.From, req.To)
	if path.Dir(req.From) == path.Dir(req.To) {
		s.act(r, "rename", req.From, req.To, 0)
	} else {
		s.act(r, "move", req.From, req.To, 0)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleCopy: POST /api/files/copy {from, to}: to is the folder it goes into.
// A taken name gets " (2)" added. Returns the path of the copy.
func (s *Server) handleCopy(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	from, err := files.CleanRel(req.From)
	if err != nil {
		fileErr(w, err)
		return
	}
	dir, err := files.CleanRel(req.To)
	if err != nil {
		fileErr(w, err)
		return
	}
	dirAbs, _ := files.Resolve(root, dir)
	if fi, err := os.Stat(dirAbs); err != nil || !fi.IsDir() {
		jsonErr(w, http.StatusBadRequest, "that folder is not there any more")
		return
	}
	to := path.Join(dir, freeName(dirAbs, path.Base(from)))
	var size int64
	err = s.Files.CopyItem(r.Context(), u.ID, root, from, to, func(n int64) error {
		size = n
		return s.Files.CheckQuota(u.ID, u.QuotaBytes, n+s.Uploads.PendingBytes(u.ID))
	})
	if err != nil {
		fileErr(w, err)
		return
	}
	s.act(r, "copy", from, to, size)
	s.arrived(u.ID, root, to)
	writeJSON(w, http.StatusCreated, map[string]any{"path": to})
}

// arrived notes a file, or everything in a folder, that AeroVault itself put
// there. The auto-sort rules leave it alone: the user chose the place.
func (s *Server) arrived(userID int64, root, rel string) {
	abs, err := files.Resolve(root, rel)
	if err != nil {
		return
	}
	root = filepath.Clean(root)
	filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		sub, _ := filepath.Rel(root, p)
		sub = "/" + filepath.ToSlash(sub)
		s.Thumbs.Warm(userID, sub, p)
		s.Files.Index.Update(userID, sub, p)
		if p == abs {
			go s.notePlace(userID, sub, p)
		}
		return nil
	})
}

// handleDelete moves items to the trash (?forever=1 deletes them for good).
// It returns the trash items so the UI can offer Undo.
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := userFrom(r)
	// One that can't be deleted does not stop the others: they are listed in
	// "failed", and only when nothing worked it is an error.
	var first error
	failed := []string{}
	fail := func(p string, err error) {
		failed = append(failed, p)
		if first == nil {
			first = err
		}
	}
	if r.URL.Query().Get("forever") == "1" {
		for _, p := range req.Paths {
			if err := s.Files.Delete(u.ID, root, p); err != nil {
				fail(p, err)
				continue
			}
			if c, err := files.CleanRel(p); err == nil {
				s.Styles.Delete(u.ID, c)
				if s.Shares != nil {
					s.Shares.Gone(u.ID, c)
				}
				if s.Tags != nil {
					s.Tags.Gone(u.ID, c)
				}
				if s.Photos != nil {
					s.Photos.Gone(u.ID, c)
				}
			}
			s.act(r, "delete", p, "", 0)
		}
		if first != nil && len(failed) == len(req.Paths) {
			fileErr(w, first)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"trashed": []files.TrashItem{}, "failed": failed})
		return
	}
	trashed := []files.TrashItem{}
	for _, p := range req.Paths {
		it, err := s.Trash.Move(u.ID, root, p)
		if err != nil {
			fail(p, err)
			continue
		}
		trashed = append(trashed, *it)
		s.act(r, "trash", p, "", it.Size)
	}
	if first != nil && len(trashed) == 0 {
		fileErr(w, first)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trashed": trashed, "failed": failed})
}

// handleZip streams a folder (?path=) or a selection (?p=...&p=...) as an
// uncompressed zip: fast and nearly free on the Pi's CPU.
func (s *Server) handleZip(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	root = filepath.Clean(root)
	name := ""
	var picks []string
	if sel := r.URL.Query()["p"]; len(sel) > 0 {
		name = "selection"
		for _, p := range sel {
			abs, err := files.Resolve(root, p)
			if err != nil || abs == root {
				fileErr(w, files.ErrBadPath)
				return
			}
			if _, err := os.Stat(abs); err != nil {
				fileErr(w, err)
				return
			}
			picks = append(picks, abs)
		}
	} else {
		abs, err := files.Resolve(root, r.URL.Query().Get("path"))
		if err != nil {
			fileErr(w, err)
			return
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.IsDir() {
			jsonErr(w, http.StatusBadRequest, "not a folder")
			return
		}
		name = filepath.Base(abs)
		if abs == root {
			name = "files"
		}
		picks = []string{abs}
	}
	writeZip(w, r, name, picks)
}

// writeZip streams the picked files and folders as an uncompressed zip.
func writeZip(w http.ResponseWriter, r *http.Request, name string, picks []string) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", name+".zip"))
	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, pick := range picks {
		base := filepath.Dir(pick)
		err := filepath.WalkDir(pick, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if err := r.Context().Err(); err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(base, p)
			hdr, _ := zip.FileInfoHeader(info)
			hdr.Name = filepath.ToSlash(rel)
			hdr.Method = zip.Store
			dst, err := zw.CreateHeader(hdr)
			if err != nil {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return nil
			}
			_, err = io.Copy(dst, f)
			f.Close()
			return err
		})
		if err != nil {
			return
		}
	}
}

// ---- chunked uploads ----

func (s *Server) handleUploadCreate(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		Path      string `json:"path"`
		Size      int64  `json:"size"`
		Overwrite bool   `json:"overwrite"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	clean, err := files.CleanRel(req.Path)
	if err != nil || !files.ValidName(path.Base(clean)) {
		fileErr(w, files.ErrBadPath)
		return
	}
	if !req.Overwrite {
		if abs, err := files.Resolve(root, clean); err == nil {
			if _, err := os.Stat(abs); err == nil {
				fileErr(w, files.ErrExists)
				return
			}
		}
	}
	if err := s.Files.CheckQuota(u.ID, u.QuotaBytes, req.Size+s.Uploads.PendingBytes(u.ID)); err != nil {
		fileErr(w, err)
		return
	}
	up, err := s.Uploads.Create(u.ID, root, clean, req.Size)
	if err != nil {
		fileErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": up.ID, "chunkSize": min(s.Cfg.MaxChunk, 16<<20)})
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) (*files.Upload, bool) {
	up, err := s.Uploads.Get(userFrom(r).ID, r.PathValue("id"))
	if err != nil {
		fileErr(w, err)
		return nil, false
	}
	return up, true
}

func (s *Server) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	up, ok := s.upload(w, r)
	if !ok {
		return
	}
	offs, received := up.Offsets()
	writeJSON(w, http.StatusOK, map[string]any{"id": up.ID, "size": up.Size, "received": received, "offsets": offs})
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	up, ok := s.upload(w, r)
	if !ok {
		return
	}
	off, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || r.ContentLength <= 0 || r.ContentLength > s.Cfg.MaxChunk {
		jsonErr(w, http.StatusBadRequest, "need offset and a Content-Length up to the chunk limit")
		return
	}
	body := http.MaxBytesReader(w, r.Body, s.Cfg.MaxChunk)
	if err := s.Uploads.WriteChunk(up, off, r.ContentLength, body); err != nil {
		fileErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUploadFinish(w http.ResponseWriter, r *http.Request) {
	up, ok := s.upload(w, r)
	if !ok {
		return
	}
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	if err := s.Uploads.Finish(up, root, r.URL.Query().Get("overwrite") == "1"); err != nil {
		fileErr(w, err)
		return
	}
	if abs, err := files.Resolve(root, up.Path); err == nil {
		setMTime(r, abs)
		s.written(up.UserID, up.Path, abs)
	}
	s.act(r, "upload", up.Path, "", up.Size)
	writeJSON(w, http.StatusOK, map[string]any{"path": up.Path, "size": up.Size})
}

func (s *Server) handleUploadCancel(w http.ResponseWriter, r *http.Request) {
	up, ok := s.upload(w, r)
	if !ok {
		return
	}
	s.Uploads.Cancel(up)
	w.WriteHeader(http.StatusNoContent)
}

// written is told about every file a user wrote (web upload, editor save,
// WebDAV): its thumbnail and search index entry are made in the background.
func (s *Server) written(userID int64, rel, abs string) {
	s.Thumbs.Warm(userID, rel, abs)
	s.Files.Index.Update(userID, rel, abs)
	go s.notePlace(userID, rel, abs)
	if s.Sorter != nil {
		s.Sorter.Written(userID, rel)
	}
}
