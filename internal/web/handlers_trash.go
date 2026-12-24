package web

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"

	"github.com/reapertakumi/aerovault/internal/files"
)

// ---- settings ----

// handlePrefs saves the user's settings (theme, accent, ...): any JSON
// object up to 8 KB. The web UI owns the keys.
func (s *Server) handlePrefs(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&raw); err != nil {
		jsonErr(w, http.StatusBadRequest, "settings must be a JSON object up to 8 KB")
		return
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		jsonErr(w, http.StatusBadRequest, "settings must be a JSON object")
		return
	}
	b, _ := json.Marshal(obj)
	if err := s.Store.SetPrefs(userFrom(r).ID, string(b)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

// ---- folder color and icon ----

func (s *Server) handleFolderStyle(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
		files.Style
	}
	if !readJSON(w, r, &req) {
		return
	}
	clean, err := files.CleanRel(req.Path)
	if err != nil || clean == "/" || !req.Style.Valid() {
		jsonErr(w, http.StatusBadRequest, "need a folder, a #rrggbb color and an icon name")
		return
	}
	abs, _ := files.Resolve(root, clean)
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		jsonErr(w, http.StatusNotFound, "folder not found")
		return
	}
	if err := s.Styles.Set(userFrom(r).ID, clean, req.Style); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, req.Style)
}

// ---- trash ----

func (s *Server) handleTrashList(w http.ResponseWriter, r *http.Request) {
	items, err := s.Trash.List(userFrom(r).ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "days": s.Versions.Retention(userFrom(r).ID).TrashDays})
}

type idsReq struct {
	IDs []string `json:"ids"`
}

func (s *Server) handleTrashRestore(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req idsReq
	if !readJSON(w, r, &req) {
		return
	}
	restored, failed := []string{}, 0
	var first error
	for _, id := range req.IDs {
		p, err := s.Trash.Restore(userFrom(r).ID, root, id)
		if err != nil { // the others still come back
			failed++
			if first == nil {
				first = err
			}
			continue
		}
		restored = append(restored, p)
		s.act(r, "restore", p, "", 0)
	}
	if first != nil && len(restored) == 0 {
		trashErr(w, first)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"paths": restored, "failed": failed})
}

func (s *Server) handleTrashDelete(w http.ResponseWriter, r *http.Request) {
	var req idsReq
	if !readJSON(w, r, &req) {
		return
	}
	n := 0
	var first error
	for _, id := range req.IDs {
		if err := s.Trash.Delete(userFrom(r).ID, id); err == nil {
			n++
		} else if first == nil {
			first = err
		}
	}
	if n > 0 {
		s.act(r, "purge", "", "", int64(n))
	}
	if first != nil && n == 0 {
		trashErr(w, first)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n, "failed": len(req.IDs) - n})
}

func (s *Server) handleTrashEmpty(w http.ResponseWriter, r *http.Request) {
	n, err := s.Trash.Empty(userFrom(r).ID)
	if err != nil && n == 0 {
		trashErr(w, err)
		return
	}
	s.act(r, "empty-trash", "", "", int64(n))
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
}

func trashErr(w http.ResponseWriter, err error) {
	if errors.Is(err, files.ErrTrashNotFound) || errors.Is(err, fs.ErrNotExist) {
		jsonErr(w, http.StatusNotFound, "that item is no longer in the trash")
		return
	}
	fileErr(w, err)
}

// styleChildren adds folder colors/icons to a listing of dir.
func (s *Server) styleChildren(userID int64, dir string, entries []files.Entry) {
	st := s.Styles.Children(userID, dir)
	vc := s.Versions.Counts(userID, dir)
	var tg map[string][]int64
	if s.Tags != nil {
		tg = s.Tags.Children(userID, dir)
	}
	for i := range entries {
		e := &entries[i]
		e.Tags = tg[e.Name]
		if v, ok := st[e.Name]; ok {
			if e.IsDir {
				e.Color, e.Icon = v.Color, v.Icon
			}
			e.Starred = v.Starred
		}
		if !e.IsDir {
			e.Versions = vc[e.Name]
		}
	}
}

// moveStyles keeps a folder's color/icon when it is renamed or moved.
func (s *Server) moveStyles(userID int64, from, to string) {
	f, err1 := files.CleanRel(from)
	t, err2 := files.CleanRel(to)
	if err1 == nil && err2 == nil && path.Clean(f) != "/" {
		s.Styles.Move(userID, f, t)
		s.Versions.Move(userID, f, t)
		if s.Shares != nil {
			s.Shares.Move(userID, f, t)
		}
		if s.Photos != nil {
			s.Photos.Move(userID, f, t)
		}
		s.othersMoved(userID, f, t)
	}
}
