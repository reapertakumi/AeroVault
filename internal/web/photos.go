package web

import (
	"net/http"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/photos"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

// ---- albums ----

func (s *Server) handleAlbums(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	list, err := s.Photos.Albums(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	// Count and show only photos that are still there: they can also be
	// deleted in ways AeroVault is not told about.
	there := func(p string) os.FileInfo {
		abs, err := files.Resolve(root, p)
		if err != nil {
			return nil
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		return fi
	}
	for i := range list {
		a := &list[i]
		_, paths, err := s.Photos.Items(u.ID, a.ID)
		if err != nil {
			continue
		}
		last := ""
		a.Count = 0
		for _, p := range paths {
			if there(p) != nil {
				a.Count++
				last = p
			}
		}
		if there(a.Cover) == nil {
			a.Cover = last
		}
		if fi := there(a.Cover); fi != nil {
			a.CoverTime, a.CoverSize = fi.ModTime().Unix(), fi.Size()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": list})
}

func albumName(n string) (string, bool) {
	n = strings.TrimSpace(n)
	return n, n != "" && len(n) <= 100
}

func (s *Server) handleAlbumCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string   `json:"name"`
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name, ok := albumName(req.Name)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "give the album a name")
		return
	}
	u := userFrom(r)
	a, err := s.Photos.Create(u.ID, name)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if len(req.Paths) > 0 {
		s.Photos.Add(u.ID, a.ID, cleanPaths(req.Paths), false)
	}
	writeJSON(w, http.StatusCreated, a)
}

func cleanPaths(in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		if c, err := files.CleanRel(p); err == nil && c != "/" {
			out = append(out, c)
		}
	}
	return out
}

func (s *Server) handleAlbumUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var req struct {
		Name  string  `json:"name"`
		Cover *string `json:"cover"` // missing: keep the one it has
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Name != "" {
		if _, ok := albumName(req.Name); !ok {
			jsonErr(w, http.StatusBadRequest, "name too long")
			return
		}
	}
	if err := s.Photos.Update(userFrom(r).ID, id, strings.TrimSpace(req.Name), req.Cover); err != nil {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAlbumDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.Photos.Delete(userFrom(r).ID, id); err != nil {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAlbum lists an album's photos that still exist.
func (s *Server) handleAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	u := userFrom(r)
	name, paths, err := s.Photos.Items(u.ID, id)
	if err != nil {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	stars, _ := s.Styles.Starred(u.ID)
	items := []found{}
	for _, p := range paths {
		abs, err := files.Resolve(root, p)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil || fi.IsDir() {
			continue
		}
		items = append(items, found{Starred: stars[p].Starred, Path: p, Name: path.Base(p), Size: fi.Size(), MTime: fi.ModTime().Unix(), Kind: thumbs.Kind(p)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "name": name, "items": items})
}

func (s *Server) handleAlbumItems(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var req struct {
		Paths  []string `json:"paths"`
		Remove bool     `json:"remove"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	n, err := s.Photos.Add(userFrom(r).ID, id, cleanPaths(req.Paths), req.Remove)
	if err != nil {
		jsonErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"changed": n})
}

// ---- places: photos on a map ----

type placed struct {
	Path  string  `json:"path"`
	Name  string  `json:"name"`
	MTime int64   `json:"mtime"`
	Lat   float64 `json:"lat"`
	Lon   float64 `json:"lon"`
	Taken int64   `json:"taken,omitempty"`
	Size  int64   `json:"size"`

	Starred bool `json:"starred,omitempty"`
}

func hasEXIF(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg":
		return true
	}
	return false
}

// handlePlaces lists the photos that know where they were taken. Places
// are read from EXIF once and kept; four photos are read at a time.
func (s *Server) handlePlaces(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var (
		mu    sync.Mutex
		out   = []placed{}
		wg    sync.WaitGroup
		sem   = make(chan struct{}, 4)
		total int
	)
	stars, _ := s.Styles.Starred(u.ID)
	put := func(f found, p photos.Place) {
		mu.Lock()
		defer mu.Unlock()
		out = append(out, placed{f.Path, f.Name, f.MTime, p.Lat, p.Lon, p.Taken, f.Size, stars[f.Path].Starred})
	}
	if !s.walkUser(w, r, func(f found) bool {
		if f.IsDir || !hasEXIF(f.Name) {
			return true
		}
		total++
		if p, ok := s.Photos.CachedPlace(u.ID, f.Path, f.Size, f.MTime); ok {
			if p.HasGPS {
				put(f, p)
			}
			return true
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(f found) {
			defer wg.Done()
			defer func() { <-sem }()
			abs, err := files.Resolve(root, f.Path)
			if err != nil {
				return
			}
			p, err := photos.ReadPlace(abs)
			if err != nil {
				return
			}
			s.Photos.SavePlace(u.ID, f.Path, f.Size, f.MTime, p)
			if p.HasGPS {
				put(f, p)
			}
		}(f)
		return true
	}) {
		return
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "photos": total})
}

// notePlace reads a new photo's place in the background (called on upload).
func (s *Server) notePlace(userID int64, rel, abs string) {
	if s.Photos == nil || !hasEXIF(rel) {
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return
	}
	if p, err := photos.ReadPlace(abs); err == nil {
		s.Photos.SavePlace(userID, rel, fi.Size(), fi.ModTime().Unix(), p)
	}
}
