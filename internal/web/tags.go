package web

import (
	"errors"
	"net/http"
	"os"
	"path"
	"strconv"

	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/tags"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

// othersMoved keeps tags and auto-sort rules on an item that was moved or
// renamed (from the web, WebDAV, a share or auto-sort).
func (s *Server) othersMoved(userID int64, from, to string) {
	if s.Tags != nil {
		s.Tags.Move(userID, from, to)
	}
	if s.Rules != nil {
		s.Rules.Move(userID, from, to)
	}
}

func tagErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, tags.ErrNotFound):
		jsonErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, tags.ErrExists):
		jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, tags.ErrName):
		jsonErr(w, http.StatusBadRequest, err.Error())
	default:
		jsonErr(w, http.StatusBadRequest, err.Error())
	}
}

func idOf(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	list, err := s.Tags.List(userFrom(r).ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": list})
}

type tagReq struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

func (s *Server) handleTagCreate(w http.ResponseWriter, r *http.Request) {
	var req tagReq
	if !readJSON(w, r, &req) {
		return
	}
	u := userFrom(r)
	if list, _ := s.Tags.List(u.ID); len(list) >= 200 {
		jsonErr(w, http.StatusBadRequest, "you have 200 tags already")
		return
	}
	t, err := s.Tags.Create(u.ID, req.Name, req.Color)
	if err != nil {
		tagErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleTagUpdate(w http.ResponseWriter, r *http.Request) {
	var req tagReq
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Tags.Update(userFrom(r).ID, idOf(r), req.Name, req.Color); err != nil {
		tagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTagDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.Tags.Delete(userFrom(r).ID, idOf(r)); err != nil {
		tagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleTagSet: POST /api/tags/{id}/items {"paths": [...], "on": true}
func (s *Server) handleTagSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
		On    bool     `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Paths) > 10000 {
		jsonErr(w, http.StatusBadRequest, "too many items at once")
		return
	}
	if err := s.Tags.Set(userFrom(r).ID, idOf(r), cleanPaths(req.Paths), req.On); err != nil {
		tagErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type taggedItem struct {
	homeItem
	Tags []int64 `json:"tags"`
}

// handleTagItems: GET /api/tags/{id}/items: the files and folders with the tag.
func (s *Server) handleTagItems(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	u := userFrom(r)
	paths, err := s.Tags.Paths(u.ID, idOf(r))
	if err != nil {
		tagErr(w, err)
		return
	}
	stars, _ := s.Styles.Starred(u.ID)
	var live []string
	items := []taggedItem{}
	for _, p := range paths {
		abs, err := files.Resolve(root, p)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				s.Tags.Gone(u.ID, p) // deleted outside AeroVault
			}
			continue
		}
		it := taggedItem{homeItem: homeItem{found: found{Path: p, Name: path.Base(p), IsDir: fi.IsDir(), MTime: fi.ModTime().Unix()}}}
		if st, ok := stars[p]; ok {
			it.Starred = true
			it.Color, it.Icon = st.Color, st.Icon
		}
		if fi.IsDir() {
			it.Items = s.Files.CountItems(abs, fi)
		} else {
			it.Size, it.Kind = fi.Size(), thumbs.Kind(it.Name)
		}
		live = append(live, p)
		items = append(items, it)
	}
	of := s.Tags.Of(u.ID, live)
	for i := range items {
		items[i].Tags = of[items[i].Path]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleTagsOf: POST /api/tags/of {paths} -> {"tags": {path: [ids]}}
func (s *Server) handleTagsOf(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": s.Tags.Of(userFrom(r).ID, req.Paths)})
}
