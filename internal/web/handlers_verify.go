package web

import (
	"errors"
	"io/fs"
	"net/http"
	"sync"

	"github.com/reapertakumi/aerovault/internal/files"
)

// handleHashes answers with the content hash (files.ContentHash) of each
// file asked for, so the browser can check uploads against the originals.
// POST {"paths": [...]} -> {"items": [{"path","size","hash"} or {"path","missing":true}]}
func (s *Server) handleHashes(w http.ResponseWriter, r *http.Request) {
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
	if len(req.Paths) > 1000 {
		jsonErr(w, http.StatusBadRequest, "at most 1000 files at once")
		return
	}
	type item struct {
		Path    string `json:"path"`
		Size    int64  `json:"size"`
		Hash    string `json:"hash,omitempty"`
		Missing bool   `json:"missing,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	out := make([]item, len(req.Paths))
	var wg sync.WaitGroup
	next := make(chan int)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				p := req.Paths[i]
				it := item{Path: p}
				abs, err := files.Resolve(root, p)
				if err == nil {
					it.Hash, it.Size, err = s.Hashes.Hash(abs)
				}
				switch {
				case errors.Is(err, fs.ErrNotExist):
					it.Missing = true
				case err != nil:
					it.Error = err.Error()
				}
				out[i] = it
			}
		}()
	}
	for i := range req.Paths {
		if r.Context().Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// handleTree lists every file below a folder (to compare it with a folder
// on the computer). GET ?path= -> {"files": [{"path","size","mtime"}], "truncated"}
func (s *Server) handleTree(w http.ResponseWriter, r *http.Request) {
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	list, truncated, err := s.Files.Tree(root, r.URL.Query().Get("path"), 200000)
	if err != nil {
		fileErr(w, err)
		return
	}
	if list == nil {
		list = []files.TreeFile{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": list, "truncated": truncated})
}
