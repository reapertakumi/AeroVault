package web

import (
	"net/http"
	"time"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/alerts"
	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/guard"
)

// alert pushes a notification to the user's phone, if they set alerts up.
func (s *Server) alert(userID int64, event, title, msg string) {
	if s.Alerts != nil {
		s.Alerts.Send(userID, event, title, msg, title, time.Minute)
	}
}

// onLogin is told about every sign-in attempt (web, 2-step, WebDAV).
func (s *Server) onLogin(userID int64, c auth.Client, method string, ok, newDevice bool) {
	if s.Alerts == nil {
		return
	}
	dev := auth.DeviceName(c.UserAgent)
	switch {
	case ok && newDevice:
		s.Alerts.Send(userID, "login", "New sign-in to AeroVault", "Signed in on "+dev+" from "+c.IP+". If this was not you, change your password and end that session in Settings.", c.UserAgent, time.Minute)
	case !ok:
		// one alert per address every 15 minutes, however many tries
		s.Alerts.Send(userID, "fail", "Failed sign-in to AeroVault", "Someone typed a wrong password for your account from "+c.IP+" ("+dev+", "+method+").", c.IP, 15*time.Minute)
	}
}

func (s *Server) handleAlertsGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Alerts.Get(userFrom(r).ID))
}

func (s *Server) handleAlertsSet(w http.ResponseWriter, r *http.Request) {
	var st alerts.Settings
	if !readJSON(w, r, &st) {
		return
	}
	if err := s.Alerts.Set(userFrom(r).ID, st); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Alerts.Get(userFrom(r).ID))
}

func (s *Server) handleAlertsTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Alerts.Test(req.URL); err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// guardTripped: a WebDAV client was stopped by the ransomware guard.
func (s *Server) guardTripped(userID int64, b guard.Block) {
	if s.Activity != nil {
		s.Activity.Add(activity.Entry{UserID: userID, Action: "guard", Device: "WebDAV · " + b.Client, IP: b.IP})
	}
	if s.Alerts != nil {
		s.Alerts.Send(userID, "guard", "AeroVault stopped a device", b.Client+" ("+b.IP+") deleted or overwrote a great many files in a few minutes, so it can no longer change files. Old copies are in the trash and in versions. If this was you, allow it again in Settings > Security.", b.IP, time.Hour)
	}
}

func (s *Server) handleGuardGet(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": s.Guard.Enabled(u.ID), "blocks": s.Guard.Blocks(u.ID),
		"threshold": guard.Threshold, "minutes": int(guard.Window.Minutes())})
}

func (s *Server) handleGuardSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Guard.SetEnabled(userFrom(r).ID, req.Enabled); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.handleGuardGet(w, r)
}

func (s *Server) handleGuardRelease(w http.ResponseWriter, r *http.Request) {
	if s.Guard.Release(userFrom(r).ID) > 0 {
		s.act(r, "guard-release", "", "", 0)
	}
	s.handleGuardGet(w, r)
}
