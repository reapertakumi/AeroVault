package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/backup"
)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.CountUsers()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	resp := map[string]any{"setupNeeded": n == 0}
	if u, err := s.sessionUser(r); err == nil {
		resp["user"] = u
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleSetup creates the first (admin) account. Only allowed while no users exist.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	if n, err := s.Store.CountUsers(); err != nil || n > 0 {
		jsonErr(w, http.StatusForbidden, "setup already completed")
		return
	}
	u, err := s.Store.CreateUser(c.Username, c.Password, true, 0)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.startSession(w, r, u)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, wait := s.Limiter.Allowed(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		jsonErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed attempts, try again in %s", wait.Round(time.Second)))
		return
	}
	var c credentials
	if !readJSON(w, r, &c) {
		return
	}
	u, err := s.Store.Authenticate(c.Username, c.Password)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidLogin) {
			s.Limiter.Fail(ip)
			s.Store.RecordLogin(s.Store.UserID(c.Username), s.client(r), "web", false, "wrong password")
			jsonErr(w, http.StatusUnauthorized, err.Error())
			return
		}
		jsonErr(w, http.StatusInternalServerError, "login failed")
		return
	}
	if u.TwoFactor {
		// the password was right; the throttle is reset only once the code is too
		writeJSON(w, http.StatusOK, map[string]any{"twoFactor": true, "ticket": s.Store.StartSecondStep(u.ID)})
		return
	}
	s.Limiter.Success(ip)
	s.Store.RecordLogin(u.ID, s.client(r), "web", true, "")
	s.startSession(w, r, u)
}

// handleLogin2FA is the second step: the code from the authenticator app or
// a recovery code, with the ticket from handleLogin.
func (s *Server) handleLogin2FA(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, wait := s.Limiter.Allowed(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		jsonErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many failed attempts, try again in %s", wait.Round(time.Second)))
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
		Code   string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u, err := s.Store.FinishSecondStep(req.Ticket, req.Code, s.client(r))
	if err != nil {
		if errors.Is(err, auth.ErrTicketExpired) {
			jsonErr(w, http.StatusGone, err.Error())
			return
		}
		s.Limiter.Fail(ip)
		jsonErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	s.Limiter.Success(ip)
	s.Store.RecordLogin(u.ID, s.client(r), "2fa", true, "")
	s.startSession(w, r, u)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *auth.User) {
	if s.setSession(w, r, u) {
		writeJSON(w, http.StatusOK, map[string]any{"user": u})
	}
}

// setSession signs this browser in (sets the cookie). On failure it has
// written the error.
func (s *Server) setSession(w http.ResponseWriter, r *http.Request, u *auth.User) bool {
	tok, err := s.Store.CreateSession(u.ID, s.client(r))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "could not create session")
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: tok, Path: "/",
		MaxAge: int(auth.SessionTTL.Seconds()), HttpOnly: true,
		Secure: s.secure(r), SameSite: http.SameSiteStrictMode,
	})
	return true
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.Store.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.secure(r), SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	used, _ := s.Files.Usage(u.ID)
	prefs, _ := s.Store.Prefs(u.ID)
	out := map[string]any{"user": u, "release": s.Release, "usedBytes": used, "trashBytes": s.Trash.Bytes(u.ID), "prefs": json.RawMessage(prefs), "video": s.Video.OK()}
	// renew the cookie: the session lives 30 days after its last use, and
	// the cookie should too (the phone app stays signed in for its backup)
	if tok := s.sessionToken(r); tok != "" {
		http.SetCookie(w, &http.Cookie{
			Name: cookieName, Value: tok, Path: "/",
			MaxAge: int(auth.SessionTTL.Seconds()), HttpOnly: true,
			Secure: s.secure(r), SameSite: http.SameSiteStrictMode,
		})
	}
	if n := s.Store.FailedSinceLastLogin(u.ID); n > 0 {
		out["failedLogins"] = n // failed sign-ins while you were away
	}
	if s.sftpOn && !s.viaProxy(r) {
		out["sftpPort"] = s.Cfg.SFTPPublicPort
	}
	if s.certPath != "" && !s.viaProxy(r) {
		// behind Tailscale/Cloudflare the address in the browser already is the right one
		out["httpsPort"] = s.Cfg.HTTPSPublicPort
		out["httpsSelfSigned"] = s.Cfg.TLSCert == ""
		out["httpPort"] = s.Cfg.HTTPPublicPort
		out["httpsRedirect"] = s.Cfg.HTTPSRedirect
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := userFrom(r)
	if _, err := s.Store.Authenticate(u.Username, req.Current); err != nil {
		jsonErr(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if err := s.Store.SetPassword(u.ID, req.New); err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.startSession(w, r, u) // old sessions were revoked; keep this browser logged in
}

// ---- admin: users ----

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.Store.ListUsers()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	type row struct {
		auth.User
		UsedBytes int64 `json:"usedBytes"`
	}
	out := make([]row, 0, len(users))
	for _, u := range users {
		used, _ := s.Files.Usage(u.ID)
		out = append(out, row{u, used})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		credentials
		IsAdmin    bool  `json:"isAdmin"`
		QuotaBytes int64 `json:"quotaBytes"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u, err := s.Store.CreateUser(req.Username, req.Password, req.IsAdmin, max(req.QuotaBytes, 0))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, auth.ErrUserExists) {
			code = http.StatusConflict
		}
		jsonErr(w, code, err.Error())
		return
	}
	s.Files.UserRoot(u.ID)
	writeJSON(w, http.StatusCreated, u)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var req struct {
		IsAdmin    bool  `json:"isAdmin"`
		QuotaBytes int64 `json:"quotaBytes"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	target, err := s.Store.GetUser(id)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "user not found")
		return
	}
	if target.IsAdmin && !req.IsAdmin {
		if n, _ := s.Store.CountAdmins(); n <= 1 {
			jsonErr(w, http.StatusBadRequest, "cannot remove the last admin")
			return
		}
	}
	if err := s.Store.UpdateUser(id, req.IsAdmin, max(req.QuotaBytes, 0)); err != nil {
		jsonErr(w, http.StatusInternalServerError, "update failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.Store.SetPassword(id, req.Password); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, auth.ErrNotFound) {
			code = http.StatusNotFound
		}
		jsonErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if id == userFrom(r).ID {
		jsonErr(w, http.StatusBadRequest, "you cannot delete your own account")
		return
	}
	if err := s.Store.DeleteUser(id); err != nil {
		jsonErr(w, http.StatusNotFound, "user not found")
		return
	}
	if r.URL.Query().Get("keepFiles") != "1" {
		s.Files.DeleteUserFiles(id)
	}
	s.Thumbs.DeleteUser(id)
	if s.Video != nil {
		s.Video.DeleteUser(id)
	}
	s.Trash.DeleteUser(id)
	s.Versions.DeleteUser(id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- admin: backups ----

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	list, err := s.Backups.List()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"running":   s.Backups.Running(),
		"phase":     s.Backups.Phase(),
		"schedule":  s.Cfg.BackupTime,
		"keep":      s.Cfg.BackupKeep,
		"snapshots": list,
	})
}

func (s *Server) handleBackupNow(w http.ResponseWriter, r *http.Request) {
	if s.Backups.Running() {
		jsonErr(w, http.StatusConflict, backup.ErrBusy.Error())
		return
	}
	go s.Backups.Run(context.Background())
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

// handleBackupCheck starts a restore check of one snapshot (?full=1 reads
// every file) in the background.
func (s *Server) handleBackupCheck(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !backup.ValidName(name) {
		jsonErr(w, http.StatusNotFound, "no such snapshot")
		return
	}
	if err := s.Backups.StartCheck(name, r.URL.Query().Get("full") == "1"); err != nil {
		if errors.Is(err, backup.ErrBusy) {
			jsonErr(w, http.StatusConflict, err.Error())
		} else {
			jsonErr(w, http.StatusNotFound, "no such snapshot")
		}
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"started": true})
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "latest" {
		name = s.Backups.Latest()
	}
	if !backup.ValidName(name) {
		jsonErr(w, http.StatusNotFound, "no such snapshot")
		return
	}
	w.Header().Set("Content-Type", "application/zstd")
	w.Header().Set("Content-Disposition", `attachment; filename="aerovault-`+name+`.tar.zst"`)
	if err := s.Backups.Export(w, name); err != nil {
		// Headers may already be sent; best effort.
		http.Error(w, "export failed: "+err.Error(), http.StatusInternalServerError)
	}
}
