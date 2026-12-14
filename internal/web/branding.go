package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/reapertakumi/aerovault/internal/branding"
)

// handleBranding: GET /api/branding, for everyone (the sign-in page too).
func (s *Server) handleBranding(w http.ResponseWriter, r *http.Request) {
	if s.Brand == nil {
		writeJSON(w, http.StatusOK, branding.Info{})
		return
	}
	writeJSON(w, http.StatusOK, s.Brand.Get())
}

// handleBrandingPicture: GET /branding/logo or /branding/wall?v=<updated>
func (s *Server) handleBrandingPicture(w http.ResponseWriter, r *http.Request) {
	if s.Brand == nil {
		http.NotFound(w, r)
		return
	}
	b, typ := s.Brand.Picture(r.PathValue("which"))
	if b == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

// handleBrandingName: PUT /api/admin/branding {"name": "..."}
func (s *Server) handleBrandingName(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Brand.SetName(req.Name); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Brand.Get())
}

// handleBrandingSet: PUT /api/admin/branding/{logo|wall} (body = picture),
// DELETE removes it.
func (s *Server) handleBrandingSet(w http.ResponseWriter, r *http.Request) {
	which := r.PathValue("which")
	limit := int64(branding.MaxLogo)
	if which == "wall" {
		limit = branding.MaxWall
	} else if which != "logo" {
		http.NotFound(w, r)
		return
	}
	var b []byte
	if r.Method == http.MethodPut {
		var err error
		b, err = io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			jsonErr(w, http.StatusRequestEntityTooLarge, "the picture is too big (logo up to 512 KB, wallpaper up to 6 MB)")
			return
		}
		if err != nil || len(b) == 0 {
			jsonErr(w, http.StatusBadRequest, "no picture")
			return
		}
	}
	if err := s.Brand.SetPicture(which, b); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Brand.Get())
}
