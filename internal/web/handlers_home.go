package web

import (
	"net/http"
	"os"
	"path"
	"sort"

	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

const (
	homeRecent = 24
	homeMedia  = 18
)

type homeItem struct {
	found
	Added   int64  `json:"added,omitempty"`
	Color   string `json:"color,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Starred bool   `json:"starred,omitempty"`
	Items   *int   `json:"items,omitempty"` // folders: how many things are in it
}

// newest keeps the n entries with the largest added time.
type newest struct {
	n     int
	items []found
}

func (t *newest) add(f found) {
	if len(t.items) == t.n && f.added <= t.items[t.n-1].added {
		return
	}
	i := sort.Search(len(t.items), func(i int) bool { return t.items[i].added < f.added })
	if len(t.items) < t.n {
		t.items = append(t.items, found{})
	}
	copy(t.items[i+1:], t.items[i:])
	t.items[i] = f
}

// handleHome: starred items, the files added or changed most recently, and
// the newest photos and videos, in one walk.
func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	u := userFrom(r)
	recent := newest{n: homeRecent}
	media := newest{n: homeMedia}
	if !s.walkUser(w, r, func(f found) bool {
		if f.IsDir {
			return true
		}
		if f.Kind == "image" || f.Kind == "video" {
			media.add(f)
		} else {
			recent.add(f)
		}
		return true
	}) {
		return
	}
	stars, order := s.Styles.Starred(u.ID)
	starred := []homeItem{}
	for _, p := range order {
		abs, err := files.Resolve(root, p)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil {
			s.Styles.SetStar(u.ID, p, false) // deleted outside AeroVault
			continue
		}
		st := stars[p]
		it := homeItem{found: found{Path: p, Name: path.Base(p), IsDir: fi.IsDir(), MTime: fi.ModTime().Unix()}, Starred: true}
		if fi.IsDir() {
			it.Color, it.Icon = st.Color, st.Icon
			it.Items = s.Files.CountItems(abs, fi)
		} else {
			it.Size, it.Kind = fi.Size(), thumbs.Kind(it.Name)
		}
		starred = append(starred, it)
	}
	isStarred := func(list []found) []homeItem {
		out := make([]homeItem, len(list))
		for i, f := range list {
			_, st := stars[f.Path]
			out[i] = homeItem{found: f, Added: f.added, Starred: st}
		}
		return out
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"starred": starred,
		"recent":  isStarred(recent.items),
		"media":   isStarred(media.items),
	})
}

// handleStar stars or unstars a file or folder.
func (s *Server) handleStar(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		Path    string `json:"path"`
		Starred bool   `json:"starred"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	clean, err := files.CleanRel(req.Path)
	if err != nil || clean == "/" {
		fileErr(w, files.ErrBadPath)
		return
	}
	abs, _ := files.Resolve(root, clean)
	if _, err := os.Stat(abs); err != nil && req.Starred {
		fileErr(w, err)
		return
	}
	if err := s.Styles.SetStar(userFrom(r).ID, clean, req.Starred); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"starred": req.Starred})
}
