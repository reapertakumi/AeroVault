package web

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/files"
	"github.com/reapertakumi/aerovault/internal/shares"
	"github.com/reapertakumi/aerovault/internal/thumbs"
)

// unlockKey signs the cookies that remember a share's password was given.
// A restart forgets them, which only means typing the password again.
var unlockKey = func() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}()

func unlockValue(sh *shares.Share) string {
	m := hmac.New(sha256.New, unlockKey)
	m.Write([]byte(sh.Token + "|" + sh.PasswordHash))
	return hex.EncodeToString(m.Sum(nil))
}

func unlockCookie(sh *shares.Share) string { return "avs_" + strconv.FormatInt(sh.ID, 10) }

// ---- managing shares (signed in) ----

func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	owned, err := s.Shares.Owned(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	withMe, err := s.Shares.WithMe(u.ID)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	root, _ := s.Files.UserRoot(u.ID)
	type row struct {
		shares.Share
		Missing bool `json:"missing,omitempty"`
		Expired bool `json:"expired,omitempty"`
	}
	now := time.Now()
	out := make([]row, 0, len(owned))
	for _, sh := range owned {
		rw := row{Share: sh, Expired: sh.Expired(now)}
		if abs, err := files.Resolve(root, sh.Path); err != nil {
			rw.Missing = true
		} else if _, err := os.Stat(abs); err != nil {
			rw.Missing = true
		}
		out = append(out, rw)
	}
	in := make([]row, 0, len(withMe))
	for _, sh := range withMe {
		in = append(in, row{Share: sh, Expired: sh.Expired(now)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"owned": out, "withMe": in})
}

type shareReq struct {
	Path         string `json:"path"`
	Kind         string `json:"kind"`
	Password     string `json:"password"`
	ClearPass    bool   `json:"clearPassword"`
	ExpiresAt    int64  `json:"expiresAt"`
	MaxDownloads int64  `json:"maxDownloads"`
	Note         string `json:"note"`
	ToUser       string `json:"toUser"`
	CanWrite     bool   `json:"canWrite"`
}

func (s *Server) handleShareCreate(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req shareReq
	if !readJSON(w, r, &req) {
		return
	}
	rel, err := files.CleanRel(req.Path)
	if err != nil {
		fileErr(w, err)
		return
	}
	abs, _ := files.Resolve(root, rel)
	fi, err := os.Stat(abs)
	if err != nil {
		fileErr(w, err)
		return
	}
	if len(req.Note) > 1000 || req.MaxDownloads < 0 || req.ExpiresAt < 0 {
		jsonErr(w, http.StatusBadRequest, "invalid settings")
		return
	}
	sh := &shares.Share{UserID: u.ID, Path: rel, IsDir: fi.IsDir(), Kind: req.Kind, ExpiresAt: req.ExpiresAt,
		MaxDownloads: req.MaxDownloads, Note: strings.TrimSpace(req.Note)}
	switch req.Kind {
	case shares.KindLink:
	case shares.KindRequest:
		if !fi.IsDir() {
			jsonErr(w, http.StatusBadRequest, "file requests need a folder")
			return
		}
		sh.MaxDownloads = 0
	case shares.KindUser:
		to, err := s.Store.UserByName(strings.TrimSpace(req.ToUser))
		if err != nil || to.ID == u.ID {
			jsonErr(w, http.StatusBadRequest, "no such user")
			return
		}
		sh.ToUser = to.ID
		sh.CanWrite = req.CanWrite && fi.IsDir()
		sh.MaxDownloads, req.Password = 0, ""
	default:
		jsonErr(w, http.StatusBadRequest, "unknown share type")
		return
	}
	if req.Password != "" {
		if sh.PasswordHash, err = auth.HashPassword(req.Password); err != nil {
			jsonErr(w, http.StatusInternalServerError, "could not hash password")
			return
		}
	}
	if err := s.Shares.Create(sh); err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	to := ""
	if sh.Kind == shares.KindUser {
		to = "@" + req.ToUser
	} else if sh.Kind == shares.KindRequest {
		to = "request"
	}
	s.act(r, "share", rel, to, 0)
	s.alert(u.ID, "share", "New share: "+path.Base(rel), "")
	writeJSON(w, http.StatusCreated, sh)
}

func (s *Server) handleShareUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var req shareReq
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Note) > 1000 || req.MaxDownloads < 0 || req.ExpiresAt < 0 {
		jsonErr(w, http.StatusBadRequest, "invalid settings")
		return
	}
	var ph *string
	if req.Password != "" || req.ClearPass {
		h := ""
		if req.Password != "" {
			var err error
			if h, err = auth.HashPassword(req.Password); err != nil {
				jsonErr(w, http.StatusInternalServerError, "could not hash password")
				return
			}
		}
		ph = &h
	}
	if err := s.Shares.Update(userFrom(r).ID, id, req.CanWrite, req.ExpiresAt, req.MaxDownloads, strings.TrimSpace(req.Note), ph); err != nil {
		jsonErr(w, http.StatusNotFound, "share not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleShareRemove stops a share (the owner), or leaves it (the user it was shared with).
func (s *Server) handleShareRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		jsonErr(w, http.StatusBadRequest, "bad id")
		return
	}
	u := userFrom(r)
	sh, err := s.Shares.Delete(u.ID, id)
	if err != nil {
		jsonErr(w, http.StatusNotFound, "share not found")
		return
	}
	s.actFor(sh.UserID, r, "unshare", sh.Path, "", 0)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleUserNames lists the other users, to pick who to share with.
func (s *Server) handleUserNames(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.ListUsers()
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	names := []string{}
	for _, u := range list {
		if u.ID != userFrom(r).ID {
			names = append(names, u.Username)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"names": names})
}

// ---- using a share (anyone with the link) ----

type shareCtx struct {
	sh     *shares.Share
	owner  *auth.User
	root   string // the owner's root
	viewer *auth.User
}

// rel maps a path inside the share to a path in the owner's files.
func (c *shareCtx) rel(p string) (string, error) {
	in, err := files.CleanRel(p)
	if err != nil {
		return "", err
	}
	if !c.sh.IsDir {
		if in != "/" && in != "/"+path.Base(c.sh.Path) {
			return "", files.ErrBadPath
		}
		return c.sh.Path, nil
	}
	return path.Join(c.sh.Path, in), nil
}

func (c *shareCtx) abs(p string) (rel, abs string, err error) {
	if rel, err = c.rel(p); err != nil {
		return
	}
	abs, err = files.Resolve(c.root, rel)
	return
}

// inside turns an owner path back into a path inside the share.
func (c *shareCtx) inside(rel string) string {
	if !c.sh.IsDir {
		return "/" + path.Base(rel)
	}
	return "/" + strings.TrimPrefix(strings.TrimPrefix(rel, c.sh.Path), "/")
}

// canWrite: file requests take uploads; a folder shared with a user can be
// changed by them if the owner allowed it.
func (c *shareCtx) canWrite() bool {
	return c.sh.Kind == shares.KindRequest || (c.sh.Kind == shares.KindUser && c.sh.CanWrite)
}

var errLocked = errors.New("password needed")

// share looks up the share in the URL and checks the visitor may use it.
func (s *Server) share(w http.ResponseWriter, r *http.Request) (*shareCtx, bool) {
	sh, err := s.Shares.ByToken(r.PathValue("token"))
	if err != nil {
		jsonErr(w, http.StatusNotFound, "this link does not exist or was turned off")
		return nil, false
	}
	if sh.Expired(time.Now()) && !s.stillLoading(r, sh) {
		jsonErr(w, http.StatusGone, "this link has expired")
		return nil, false
	}
	c := &shareCtx{sh: sh}
	c.viewer, _ = s.sessionUser(r)
	if sh.Kind == shares.KindUser {
		if c.viewer == nil {
			jsonErr(w, http.StatusUnauthorized, "sign in to open this shared folder")
			return nil, false
		}
		if c.viewer.ID != sh.ToUser && c.viewer.ID != sh.UserID {
			jsonErr(w, http.StatusNotFound, "this link does not exist or was turned off")
			return nil, false
		}
	}
	if sh.PasswordHash != "" && (c.viewer == nil || c.viewer.ID != sh.UserID) {
		ck, err := r.Cookie(unlockCookie(sh))
		if err != nil || !hmac.Equal([]byte(ck.Value), []byte(unlockValue(sh))) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": errLocked.Error(), "locked": true})
			return nil, false
		}
	}
	if c.owner, err = s.Store.GetUser(sh.UserID); err != nil {
		jsonErr(w, http.StatusNotFound, "this link does not exist or was turned off")
		return nil, false
	}
	if c.root, err = s.Files.UserRoot(sh.UserID); err != nil {
		fileErr(w, err)
		return nil, false
	}
	return c, true
}

// partial remembers who is loading a file of a limited share in parts (a
// video player, or a download that resumes): all parts within six hours are
// one download, and the visitor may finish it when it was the last one.
var partial = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

const partialFor = 6 * time.Hour

func (s *Server) partialKey(r *http.Request, sh *shares.Share) string {
	p, _ := files.CleanRel(r.URL.Query().Get("path"))
	return sh.Token + "|" + s.clientIP(r) + "|" + p
}

// newPart notes a request for part of a file and tells whether it is the
// first one of that download.
func (s *Server) newPart(r *http.Request, sh *shares.Share) bool {
	key, now := s.partialKey(r, sh), time.Now()
	partial.Lock()
	defer partial.Unlock()
	if t, ok := partial.m[key]; ok && now.Sub(t) < partialFor {
		return false
	}
	if len(partial.m) > 10000 {
		for k, t := range partial.m {
			if now.Sub(t) >= partialFor {
				delete(partial.m, k)
			}
		}
	}
	partial.m[key] = now
	return true
}

// stillLoading: the share ran out of downloads (not of time), but this is a
// further part of one that was counted.
func (s *Server) stillLoading(r *http.Request, sh *shares.Share) bool {
	if r.Header.Get("Range") == "" || !strings.HasSuffix(r.URL.Path, "/file") || sh.ExpiresAt > 0 && time.Now().Unix() >= sh.ExpiresAt {
		return false
	}
	partial.Lock()
	defer partial.Unlock()
	t, ok := partial.m[s.partialKey(r, sh)]
	return ok && time.Since(t) < partialFor
}

// shareSeen throttles "share-open" activity entries to one per visitor and
// share every half hour.
var shareSeen = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

func firstVisit(key string) bool {
	shareSeen.Lock()
	defer shareSeen.Unlock()
	now := time.Now()
	if t, ok := shareSeen.m[key]; ok && now.Sub(t) < 30*time.Minute {
		return false
	}
	if len(shareSeen.m) > 10000 {
		for k, t := range shareSeen.m {
			if now.Sub(t) > 30*time.Minute {
				delete(shareSeen.m, k)
			}
		}
	}
	shareSeen.m[key] = now
	return true
}

// handleShareMeta: GET /api/s/{token}
func (s *Server) handleShareMeta(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	_, abs, err := c.abs("/")
	if err == nil {
		_, err = os.Stat(abs)
	}
	if err != nil {
		jsonErr(w, http.StatusNotFound, "the shared item is no longer there")
		return
	}
	mine := c.viewer != nil && c.viewer.ID == c.sh.UserID
	if !mine && firstVisit(c.sh.Token+"|"+s.clientIP(r)) {
		s.Shares.Count(c.sh.ID, "views")
		s.actFor(c.sh.UserID, r, "share-open", c.sh.Path, "", 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": path.Base(c.sh.Path), "isDir": c.sh.IsDir, "kind": c.sh.Kind, "owner": c.owner.Username,
		"note": c.sh.Note, "expiresAt": c.sh.ExpiresAt, "canWrite": c.canWrite(),
		"canList":       c.sh.Kind != shares.KindRequest,
		"signedIn":      c.viewer != nil,
		"downloadsLeft": max(c.sh.MaxDownloads-c.sh.Downloads, 0), "maxDownloads": c.sh.MaxDownloads,
	})
}

// handleShareUnlock: POST /api/s/{token}/unlock {password}
func (s *Server) handleShareUnlock(w http.ResponseWriter, r *http.Request) {
	sh, err := s.Shares.ByToken(r.PathValue("token"))
	if err != nil || sh.PasswordHash == "" {
		jsonErr(w, http.StatusNotFound, "this link does not exist or was turned off")
		return
	}
	key := "share|" + s.clientIP(r)
	if ok, wait := s.Limiter.Allowed(key); !ok {
		jsonErr(w, http.StatusTooManyRequests, fmt.Sprintf("too many tries, wait %d seconds", int(wait.Seconds())+1))
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if ok, _ := auth.VerifyPassword(req.Password, sh.PasswordHash); !ok {
		s.Limiter.Fail(key)
		jsonErr(w, http.StatusForbidden, "wrong password")
		return
	}
	s.Limiter.Success(key)
	http.SetCookie(w, &http.Cookie{Name: unlockCookie(sh), Value: unlockValue(sh), Path: "/api/s/" + sh.Token,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || s.fromTrustedProxy(r) && r.Header.Get("X-Forwarded-Proto") == "https",
		MaxAge: 7 * 24 * 3600})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleShareList: GET /api/s/{token}/list?path=
func (s *Server) handleShareList(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if c.sh.Kind == shares.KindRequest {
		jsonErr(w, http.StatusForbidden, "this link only takes uploads")
		return
	}
	rel, abs, err := c.abs(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		fileErr(w, err)
		return
	}
	var entries []files.Entry
	if fi.IsDir() {
		if entries, err = s.Files.List(c.root, rel); err != nil {
			fileErr(w, err)
			return
		}
	} else {
		entries = []files.Entry{{Name: fi.Name(), Size: fi.Size(), ModTime: fi.ModTime().Unix()}}
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": c.inside(rel), "entries": entries})
}

// handleShareFile: GET /api/s/{token}/file?path=&download=1
func (s *Server) handleShareFile(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if c.sh.Kind == shares.KindRequest {
		jsonErr(w, http.StatusForbidden, "this link only takes uploads")
		return
	}
	rel, abs, err := c.abs(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	// A download counts once, not every chunk a video player asks for. It
	// counts before it is sent, or many at the same time would pass the limit.
	if fi, err := os.Stat(abs); err == nil && !fi.IsDir() && r.Method == http.MethodGet && (c.viewer == nil || c.viewer.ID != c.sh.UserID) {
		if r.Header.Get("Range") == "" || s.newPart(r, c.sh) {
			if !s.Shares.TakeDownload(c.sh.ID) {
				jsonErr(w, http.StatusGone, "this link has expired")
				return
			}
			if r.URL.Query().Get("download") == "1" {
				s.actFor(c.sh.UserID, r, "share-download", rel, "", 0)
			}
		}
	}
	serveFile(w, r, abs, r.URL.Query().Get("download") == "1")
}

// handleShareThumb: GET /api/s/{token}/thumb?path=&s=preview
func (s *Server) handleShareThumb(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok || c.sh.Kind == shares.KindRequest {
		if ok {
			jsonErr(w, http.StatusForbidden, "this link only takes uploads")
		}
		return
	}
	rel, abs, err := c.abs(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() {
		jsonErr(w, http.StatusNotFound, "not a file")
		return
	}
	box := thumbs.Thumb
	if r.URL.Query().Get("s") == "preview" {
		box = thumbs.Preview
	}
	p, err := s.Thumbs.Get(c.sh.UserID, rel, abs, fi, box)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		jsonErr(w, http.StatusNotFound, "no thumbnail")
		return
	}
	f, err := os.Open(p)
	if err != nil {
		fileErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// handleShareZip: GET /api/s/{token}/zip?path=
func (s *Server) handleShareZip(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if c.sh.Kind == shares.KindRequest {
		jsonErr(w, http.StatusForbidden, "this link only takes uploads")
		return
	}
	rel, abs, err := c.abs(r.URL.Query().Get("path"))
	if err != nil {
		fileErr(w, err)
		return
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		jsonErr(w, http.StatusBadRequest, "not a folder")
		return
	}
	if c.viewer == nil || c.viewer.ID != c.sh.UserID {
		if !s.Shares.TakeDownload(c.sh.ID) {
			jsonErr(w, http.StatusGone, "this link has expired")
			return
		}
		s.actFor(c.sh.UserID, r, "share-download", rel, "", 0)
	}
	writeZip(w, r, path.Base(rel), []string{filepath.Clean(abs)})
}

// freeName returns name, or "name (2).ext" and so on if it is taken in dir.
func freeName(dir, name string) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 10000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if _, err := os.Lstat(filepath.Join(dir, n)); errors.Is(err, os.ErrNotExist) {
			return n
		}
	}
	return fmt.Sprintf("%s (%d)%s", stem, time.Now().UnixNano(), ext)
}

// handleShareUpload: PUT /api/s/{token}/upload?path=dir&name= (body = file)
// Uploads never replace a file: a taken name gets " (2)" added.
func (s *Server) handleShareUpload(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if !c.canWrite() {
		jsonErr(w, http.StatusForbidden, "this link does not take uploads")
		return
	}
	name := r.URL.Query().Get("name")
	if !files.ValidName(name) {
		fileErr(w, files.ErrBadPath)
		return
	}
	dir := r.URL.Query().Get("path")
	if c.sh.Kind == shares.KindRequest {
		dir = "/" // people with a request link see nothing, so they upload to its folder
	}
	drel, dabs, err := c.abs(dir)
	if err != nil {
		fileErr(w, err)
		return
	}
	if fi, err := os.Stat(dabs); err != nil || !fi.IsDir() {
		jsonErr(w, http.StatusBadRequest, "not a folder")
		return
	}
	if r.ContentLength < 0 {
		jsonErr(w, http.StatusLengthRequired, "size needed")
		return
	}
	if err := s.Files.CheckQuota(c.owner.ID, c.owner.QuotaBytes, r.ContentLength+s.Uploads.PendingBytes(c.owner.ID)); err != nil {
		fileErr(w, err)
		return
	}
	tmp, n, err := s.Files.Spool(http.MaxBytesReader(w, r.Body, r.ContentLength))
	if err != nil {
		fileErr(w, err)
		return
	}
	want, rel := name, ""
	for range 100 { // someone else may take the free name at the same moment
		name = freeName(dabs, want)
		rel = path.Join(drel, name)
		if err = s.Files.Place(c.owner.ID, c.root, rel, tmp, false); !errors.Is(err, files.ErrExists) {
			break
		}
	}
	if err != nil {
		os.Remove(tmp)
		fileErr(w, err)
		return
	}
	abs, _ := files.Resolve(c.root, rel)
	s.written(c.owner.ID, rel, abs)
	s.Shares.Count(c.sh.ID, "uploads")
	who := "share-upload"
	if c.viewer != nil && c.viewer.ID == c.owner.ID {
		who = "upload"
	}
	s.actFor(c.owner.ID, r, who, rel, "", n)
	if who == "share-upload" {
		by := "someone"
		if c.viewer != nil {
			by = c.viewer.Username
		}
		s.alert(c.owner.ID, "share", "New upload: "+name, by+" uploaded "+name+" to "+path.Base(c.sh.Path))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": name, "bytes": n})
}

// handleShareMkdir: POST /api/s/{token}/mkdir {path}
func (s *Server) handleShareMkdir(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if c.sh.Kind != shares.KindUser || !c.sh.CanWrite {
		jsonErr(w, http.StatusForbidden, "read only")
		return
	}
	var req pathReq
	if !readJSON(w, r, &req) {
		return
	}
	rel, _, err := c.abs(req.Path)
	if err != nil || rel == c.sh.Path || !files.ValidName(path.Base(rel)) {
		fileErr(w, files.ErrBadPath)
		return
	}
	if err := s.Files.Mkdir(c.root, rel); err != nil {
		fileErr(w, err)
		return
	}
	s.actFor(c.owner.ID, r, "mkdir", rel, "@"+c.viewer.Username, 0)
	writeJSON(w, http.StatusCreated, map[string]bool{"ok": true})
}

// handleShareDelete: POST /api/s/{token}/delete {paths}: to the owner's trash.
func (s *Server) handleShareDelete(w http.ResponseWriter, r *http.Request) {
	c, ok := s.share(w, r)
	if !ok {
		return
	}
	if c.sh.Kind != shares.KindUser || !c.sh.CanWrite {
		jsonErr(w, http.StatusForbidden, "read only")
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	for _, p := range req.Paths {
		rel, _, err := c.abs(p)
		if err != nil || rel == c.sh.Path {
			fileErr(w, files.ErrBadPath)
			return
		}
		it, err := s.Trash.Move(c.owner.ID, c.root, rel)
		if err != nil {
			fileErr(w, err)
			return
		}
		s.actFor(c.owner.ID, r, "trash", rel, "@"+c.viewer.Username, it.Size)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// shareMoved keeps shares on an item when it is moved or renamed.
func (s *Server) shareMoved(userID int64, from, to string) {
	if s.Shares == nil {
		return
	}
	f, err1 := files.CleanRel(from)
	t, err2 := files.CleanRel(to)
	if err1 == nil && err2 == nil {
		s.Shares.Move(userID, f, t)
		if s.Photos != nil {
			s.Photos.Move(userID, f, t)
		}
		s.othersMoved(userID, f, t)
	}
}
