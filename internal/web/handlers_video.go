package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/thumbs"
	"github.com/reapertakumi/aerovault/internal/video"
)

func videoErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, video.ErrNoFFmpeg):
		jsonErr(w, http.StatusNotImplemented, err.Error())
	case errors.Is(err, video.ErrNoJob):
		jsonErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, video.ErrBusy):
		jsonErr(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, video.ErrUnread):
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
	default:
		fileErr(w, err)
	}
}

// statVideo is statRel for a video.
func (s *Server) statVideo(w http.ResponseWriter, r *http.Request) (abs string, ok bool) {
	rel, abs, _, ok := s.statRel(w, r)
	if ok && thumbs.Kind(rel) != "video" {
		jsonErr(w, http.StatusBadRequest, "not a video")
		return "", false
	}
	return abs, ok
}

// handleVideoInfo: GET /api/video?path= -> length, size and codec, and
// whether a copy for playing is there already.
func (s *Server) handleVideoInfo(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.statVideo(w, r)
	if !ok {
		return
	}
	i, err := s.Video.Probe(r.Context(), abs)
	if err != nil {
		videoErr(w, err)
		return
	}
	_, ready := s.Video.Ready(userFrom(r).ID, abs)
	small := map[string]int{}
	small["w"], small["h"] = i.OutSize(1920)
	full := map[string]int{}
	full["w"], full["h"] = i.OutSize(0)
	writeJSON(w, http.StatusOK, map[string]any{"info": i, "ready": ready, "full": full, "small": small})
}

// handleVideoPlay: POST /api/video/play?path= makes a copy every browser can
// play, or tells how far it is. The page asks again until it is ready.
func (s *Server) handleVideoPlay(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.statVideo(w, r)
	if !ok {
		return
	}
	st, err := s.Video.Play(userFrom(r).ID, abs)
	if err != nil {
		videoErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handleVideoPlayable: GET /api/video/play?path= is that copy.
func (s *Server) handleVideoPlayable(w http.ResponseWriter, r *http.Request) {
	abs, ok := s.statVideo(w, r)
	if !ok {
		return
	}
	p, ok := s.Video.Ready(userFrom(r).ID, abs)
	if !ok {
		jsonErr(w, http.StatusNotFound, "not made yet")
		return
	}
	f, err := os.Open(p)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", `"`+strings.TrimSuffix(filepath.Base(p), ".mp4")+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
}

const (
	maxCaptions  = 60
	maxVideoEdit = 48 << 20 // the request: the captions are pictures
)

// handleVideoEdit: POST /api/video/edit cuts a video and draws captions into
// it. The captions come as pictures the page drew, so they look exactly as
// they did there, in any font and with emoji.
func (s *Server) handleVideoEdit(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req struct {
		Path      string  `json:"path"`
		Start     float64 `json:"start"`
		End       float64 `json:"end"`
		Edge      int     `json:"edge"`
		Overwrite bool    `json:"overwrite"`
		Captions  []struct {
			PNG  []byte  `json:"png"` // base64
			X    int     `json:"x"`
			Y    int     `json:"y"`
			From float64 `json:"from"`
			To   float64 `json:"to"`
		} `json:"captions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxVideoEdit)).Decode(&req); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid JSON body, or too many big captions")
		return
	}
	rel, err := files.CleanRel(req.Path)
	if err != nil {
		fileErr(w, err)
		return
	}
	abs, err := files.Resolve(root, rel)
	if err != nil {
		fileErr(w, err)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		fileErr(w, err)
		return
	}
	if fi.IsDir() || thumbs.Kind(rel) != "video" {
		jsonErr(w, http.StatusBadRequest, "not a video")
		return
	}
	if req.Start < 0 || req.End < 0 || (req.End > 0 && req.End <= req.Start) || req.Edge < 0 || len(req.Captions) > maxCaptions {
		jsonErr(w, http.StatusBadRequest, "that trim or those captions are not possible")
		return
	}
	ext := strings.ToLower(path.Ext(rel))
	native := ext == ".mp4" || ext == ".m4v" || ext == ".mov"
	if req.Overwrite && !native {
		jsonErr(w, http.StatusBadRequest, "a "+ext+" video can only be saved as a copy: the result is an .mp4")
		return
	}
	e := video.Edit{Src: abs, Start: req.Start, End: req.End, Edge: req.Edge, MOV: ext == ".mov"}
	if req.Edge > 0 && req.Edge < 320 {
		e.Edge = 320
	}
	for _, c := range req.Captions {
		cfg, err := png.DecodeConfig(bytes.NewReader(c.PNG))
		if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || c.X < 0 || c.Y < 0 || c.To <= c.From {
			jsonErr(w, http.StatusBadRequest, "a caption can't be read")
			return
		}
		e.Captions = append(e.Captions, video.Caption{PNG: c.PNG, X: c.X, Y: c.Y, From: c.From, To: c.To})
	}
	if err := s.Files.CheckQuota(u.ID, u.QuotaBytes, s.Uploads.PendingBytes(u.ID)); err != nil {
		fileErr(w, err)
		return
	}
	was := fileVersion(fi)
	later := r.WithContext(context.WithoutCancel(r.Context()))
	st, err := s.Video.Edit(u.ID, e, func(tmp string) (any, error) {
		done, err := os.Stat(tmp)
		if err != nil {
			return nil, err
		}
		if s.Files.CheckQuota(u.ID, u.QuotaBytes, done.Size()+s.Uploads.PendingBytes(u.ID)) != nil {
			return nil, errors.New("your storage is full")
		}
		to, when := rel, fi.ModTime()
		if req.Overwrite {
			now, err := os.Stat(abs)
			if err != nil {
				return nil, errors.New("the video was moved or deleted meanwhile")
			}
			if fileVersion(now) != was {
				return nil, errors.New("the video was changed meanwhile, so it was not overwritten")
			}
			when = when.Add(time.Second) // the same date for people, a new one for the browser's cache
		} else {
			name := strings.TrimSuffix(path.Base(rel), path.Ext(rel)) + " (edited)"
			if native {
				name += path.Ext(rel)
			} else {
				name += ".mp4"
			}
			to = path.Join(path.Dir(rel), freeName(filepath.Dir(abs), name))
		}
		os.Chtimes(tmp, when, when)
		if err := s.Files.Place(u.ID, root, to, tmp, req.Overwrite); err != nil {
			if errors.Is(err, files.ErrExists) {
				err = errors.New("a file with that name appeared meanwhile")
			}
			return nil, err
		}
		s.act(later, "save", to, "", done.Size())
		s.arrived(u.ID, root, to)
		return map[string]any{"path": to, "size": done.Size(), "mtime": when.Unix()}, nil
	})
	if err != nil {
		videoErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) handleVideoJob(w http.ResponseWriter, r *http.Request) {
	st, err := s.Video.Job(userFrom(r).ID, r.PathValue("id"))
	if err != nil {
		videoErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleVideoStop(w http.ResponseWriter, r *http.Request) {
	if err := s.Video.Cancel(userFrom(r).ID, r.PathValue("id")); err != nil {
		videoErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
