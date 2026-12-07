package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/update"
)

// ---- 2-step login and app passwords (Settings → Security) ----

func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	apps, err := s.Store.ListAppPasswords(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	sessions, err := s.Store.ListSessions(u.ID, s.sessionToken(r))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	history, err := s.Store.LoginHistory(u.ID, 50)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"twoFactor":    u.TwoFactor,
		"recoveryLeft": s.Store.RecoveryLeft(u.ID),
		"appPasswords": apps,
		"sessions":     sessions,
		"history":      history,
	})
}

func (s *Server) sessionToken(r *http.Request) string {
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

// handleEndSession signs out one browser or app (a lost phone, say).
func (s *Server) handleEndSession(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.Store.EndSession(userFrom(r).ID, id); err != nil {
		jsonErr(w, http.StatusNotFound, "that device is already signed out")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleEndOtherSessions signs out everywhere except here.
func (s *Server) handleEndOtherSessions(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.EndOtherSessions(userFrom(r).ID, s.sessionToken(r))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"ended": n})
}

// checkPassword makes sure the person at the keyboard knows the password
// before security settings change.
func (s *Server) checkPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	ip := s.clientIP(r)
	if ok, _ := s.Limiter.Allowed(ip); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return false
	}
	if _, err := s.Store.Authenticate(userFrom(r).Username, password); err != nil {
		s.Limiter.Fail(ip)
		jsonErr(w, http.StatusForbidden, "your password is wrong")
		return false
	}
	return true
}

// handle2FASetup makes a new secret and its QR code. Nothing is saved until
// the user proves with a code that the app has it.
func (s *Server) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	secret := auth.NewTOTPSecret()
	uri := auth.OTPAuthURI("AeroVault", u.Username, secret)
	svg, err := auth.QRSVG(uri)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "could not make the QR code")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "uri": uri, "qr": svg})
}

func (s *Server) handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Secret   string `json:"secret"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) || !s.checkPassword(w, r, req.Password) {
		return
	}
	u := userFrom(r)
	codes, err := s.Store.EnableTOTP(u.ID, req.Secret, req.Code)
	if err != nil {
		if errors.Is(err, auth.ErrBadCode) {
			jsonErr(w, http.StatusBadRequest, "that code is not right; check the time on your phone and try the newest code")
			return
		}
		jsonErr(w, http.StatusInternalServerError, "could not turn on 2-step login")
		return
	}
	// sign out everywhere else: those sessions never gave a code
	s.Store.DeleteSessions(u.ID)
	u.TwoFactor = true
	if s.setSession(w, r, u) {
		writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	}
}

func (s *Server) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) || !s.checkPassword(w, r, req.Password) {
		return
	}
	if err := s.Store.DisableTOTP(userFrom(r).ID); err != nil {
		jsonErr(w, http.StatusInternalServerError, "could not turn off 2-step login")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) || !s.checkPassword(w, r, req.Password) {
		return
	}
	u := userFrom(r)
	if !u.TwoFactor {
		jsonErr(w, http.StatusBadRequest, "2-step login is off")
		return
	}
	codes, err := s.Store.NewRecoveryCodes(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
}

func (s *Server) handleAppPasswordCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	pw, a, err := s.Store.CreateAppPassword(userFrom(r).ID, req.Name)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"password": pw, "item": a})
}

func (s *Server) handleAppPasswordDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || s.Store.DeleteAppPassword(userFrom(r).ID, id) != nil {
		jsonErr(w, http.StatusNotFound, "no such app password")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAdminReset2FA turns 2-step login off for someone who lost their phone
// and their recovery codes.
func (s *Server) handleAdminReset2FA(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok || s.Store.DisableTOTP(id) != nil {
		jsonErr(w, http.StatusNotFound, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- update notice (admins) ----

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if s.Updates == nil {
		writeJSON(w, http.StatusOK, update.Info{Current: s.Version})
		return
	}
	i := s.Updates.Info()
	if i.Enabled && i.CheckedAt == 0 {
		i = s.Updates.Check(r.Context()) // first look since the server started
	}
	writeJSON(w, http.StatusOK, i)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.Updates == nil {
		writeJSON(w, http.StatusOK, update.Info{Current: s.Version})
		return
	}
	writeJSON(w, http.StatusOK, s.Updates.Check(r.Context()))
}
