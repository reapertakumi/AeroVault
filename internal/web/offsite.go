package web

import (
	"context"
	"net/http"
	"time"

	"github.com/reapertakumi/aerovault/internal/offsite"
)

// ---- Admin → Off-site copy ----

func (s *Server) offsiteView() map[string]any {
	c := s.Offsite.Get()
	hasSecret, hasPass := c.SecretKey != "", c.Passphrase != ""
	c.SecretKey, c.Passphrase = "", ""
	return map[string]any{"config": c, "hasSecret": hasSecret, "hasPassphrase": hasPass, "status": s.Offsite.Status()}
}

func (s *Server) handleOffsiteGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.offsiteView())
}

func (s *Server) handleOffsiteSet(w http.ResponseWriter, r *http.Request) {
	var c offsite.Config
	if !readJSON(w, r, &c) {
		return
	}
	if err := s.Offsite.Set(c); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.offsiteView())
}

func (s *Server) handleOffsiteTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := s.Offsite.Test(ctx); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleOffsiteRun sends the newest snapshot now.
func (s *Server) handleOffsiteRun(w http.ResponseWriter, r *http.Request) {
	name := s.Backups.Latest()
	if name == "" {
		jsonErr(w, http.StatusConflict, "make a backup first")
		return
	}
	if !s.Offsite.Get().Enabled {
		jsonErr(w, http.StatusConflict, "turn the off-site copy on first")
		return
	}
	if s.Offsite.Status().Running {
		jsonErr(w, http.StatusConflict, "already running")
		return
	}
	go s.Offsite.Sync(context.Background(), s.Backups.Dir(name))
	writeJSON(w, http.StatusAccepted, s.offsiteView())
}
