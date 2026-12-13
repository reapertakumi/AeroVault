package web

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/reapertakumi/aerovault/internal/auth"
)

// Passkeys need a real host name (raspberrypi.local, a domain) and HTTPS;
// browsers refuse them on a bare IP address or plain http (localhost aside).

// relyingParty builds the WebAuthn settings for the host the browser used.
func (s *Server) relyingParty(r *http.Request) (*webauthn.WebAuthn, error) {
	host := r.Host
	if s.fromTrustedProxy(r) {
		if h := r.Header.Get("X-Forwarded-Host"); h != "" {
			host = h
		}
	}
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	if net.ParseIP(strings.Trim(name, "[]")) != nil {
		return nil, errors.New("passkeys need a name like raspberrypi.local or your own domain, not an IP address")
	}
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	if scheme == "http" && name != "localhost" {
		return nil, errors.New("passkeys need the HTTPS address")
	}
	return webauthn.New(&webauthn.Config{RPID: name, RPDisplayName: "AeroVault", RPOrigins: []string{scheme + "://" + host}})
}

// ceremonies holds the challenge of each passkey sign-in or set-up in progress.
var ceremonies = struct {
	sync.Mutex
	m map[string]ceremony
}{m: map[string]ceremony{}}

type ceremony struct {
	sess    *webauthn.SessionData
	userID  int64
	name    string
	expires time.Time
}

func putCeremony(c ceremony) string {
	b := make([]byte, 16)
	rand.Read(b)
	t := hex.EncodeToString(b)
	c.expires = time.Now().Add(5 * time.Minute)
	ceremonies.Lock()
	defer ceremonies.Unlock()
	now := time.Now()
	for k, v := range ceremonies.m {
		if now.After(v.expires) {
			delete(ceremonies.m, k)
		}
	}
	if len(ceremonies.m) > 2000 {
		return ""
	}
	ceremonies.m[t] = c
	return t
}

func takeCeremony(t string) (ceremony, bool) {
	ceremonies.Lock()
	defer ceremonies.Unlock()
	c, ok := ceremonies.m[t]
	delete(ceremonies.m, t)
	return c, ok && time.Now().Before(c.expires)
}

func (s *Server) handlePasskeyList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListPasskeys(userFrom(r).ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	_, rpErr := s.relyingParty(r)
	why := ""
	if rpErr != nil {
		why = rpErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": list, "unavailable": why})
}

// handlePasskeyBegin: POST /api/me/passkeys/begin {name}
func (s *Server) handlePasskeyBegin(w http.ResponseWriter, r *http.Request) {
	rp, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 60 {
		req.Name = auth.DeviceName(r.UserAgent())
	}
	wu, err := s.Store.WebUser(userFrom(r).ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	excl := []protocol.CredentialDescriptor{}
	for _, c := range wu.Creds {
		excl = append(excl, c.Descriptor())
	}
	opts, sess, err := rp.BeginRegistration(wu,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(excl))
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	t := putCeremony(ceremony{sess: sess, userID: wu.ID, name: req.Name})
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t, "options": opts})
}

// handlePasskeyFinish: POST /api/me/passkeys/finish?ticket= (body: the browser's answer)
func (s *Server) handlePasskeyFinish(w http.ResponseWriter, r *http.Request) {
	rp, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, ok := takeCeremony(r.URL.Query().Get("ticket"))
	u := userFrom(r)
	if !ok || c.userID != u.ID {
		jsonErr(w, http.StatusGone, "that took too long, try again")
		return
	}
	wu, err := s.Store.WebUser(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	cred, err := rp.FinishRegistration(wu, *c.sess, r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "the passkey could not be checked: "+protoErr(err))
		return
	}
	if err := s.Store.AddPasskey(u.ID, c.name, cred); err != nil {
		jsonErr(w, http.StatusConflict, "this passkey is already added")
		return
	}
	s.act(r, "passkey-add", "", "", 0)
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

func protoErr(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.DevInfo != "" {
		return pe.DevInfo
	}
	return err.Error()
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if err := s.Store.DeletePasskey(userFrom(r).ID, id); err != nil {
		jsonErr(w, http.StatusNotFound, "passkey not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handlePasskeyLoginBegin: POST /api/login/passkey/begin
func (s *Server) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	rp, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	opts, sess, err := rp.BeginDiscoverableLogin()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	t := putCeremony(ceremony{sess: sess})
	if t == "" {
		jsonErr(w, http.StatusTooManyRequests, "busy, try again in a minute")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t, "options": opts})
}

// handlePasskeyLoginFinish: POST /api/login/passkey/finish?ticket=
// A passkey proves both who you are and that you have your device, so it
// stands in for the password and the 2-step code.
func (s *Server) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if ok, _ := s.Limiter.Allowed(ip); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}
	rp, err := s.relyingParty(r)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, ok := takeCeremony(r.URL.Query().Get("ticket"))
	if !ok || c.userID != 0 {
		jsonErr(w, http.StatusGone, "that took too long, try again")
		return
	}
	var found *auth.WebUser
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	user, cred, err := rp.FinishPasskeyLogin(func(rawID, handle []byte) (webauthn.User, error) {
		wu, err := s.Store.WebUser(auth.UserIDFromHandle(handle))
		if err != nil {
			return nil, err
		}
		found = wu
		return wu, nil
	}, *c.sess, r)
	if err != nil || user == nil || found == nil {
		s.Limiter.Fail(ip)
		if found != nil {
			s.Store.RecordLogin(found.ID, s.client(r), "passkey", false, "passkey not accepted")
		}
		jsonErr(w, http.StatusUnauthorized, "this passkey is not registered here, or it was removed")
		return
	}
	s.Limiter.Success(ip)
	s.Store.UsedPasskey(found.ID, cred)
	s.Store.RecordLogin(found.ID, s.client(r), "passkey", true, "")
	s.startSession(w, r, found.User)
}
