package web

import (
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reapertakumi/aerovault/internal/activity"
	"github.com/reapertakumi/aerovault/internal/auth"
	"github.com/reapertakumi/aerovault/internal/sftpd"
)

// act records something the signed-in user did.
func (s *Server) act(r *http.Request, action, path, to string, size int64) {
	s.actFor(userFrom(r).ID, r, action, path, to, size)
}

func (s *Server) actFor(userID int64, r *http.Request, action, path, to string, size int64) {
	if s.Activity == nil {
		return
	}
	s.Activity.Add(activity.Entry{UserID: userID, Action: action, Path: path, To: to, Size: size,
		Device: auth.DeviceName(r.UserAgent()), IP: s.clientIP(r)})
}

// davAct records a change made over WebDAV; junk files apps scatter
// around (Office lock files, macOS ._ files) are left out.
func (s *Server) davAct(userID int64, r *http.Request, action, p, to string, size int64) {
	s.driveAct(activity.Entry{UserID: userID, Action: action, Path: p, To: to, Size: size,
		Device: "WebDAV · " + auth.DeviceName(r.UserAgent()), IP: s.clientIP(r)})
}

func (s *Server) driveAct(e activity.Entry) {
	b := path.Base(e.Path)
	if strings.HasPrefix(b, "~$") || strings.HasPrefix(b, "._") || strings.HasPrefix(b, ".~lock") || b == ".DS_Store" ||
		strings.EqualFold(b, "Thumbs.db") || strings.EqualFold(b, "desktop.ini") || strings.HasSuffix(b, ".tmp") {
		return
	}
	if s.Activity != nil {
		s.Activity.Add(e)
	}
}

// sftpServer serves the same files as WebDAV, with the same rules. Call it
// after Handler.
func (s *Server) sftpServer() *sftpd.Server {
	return &sftpd.Server{Store: s.Store, Files: s.Files, Trash: s.Trash, Styles: s.Styles, Versions: s.Versions, Limiter: s.Limiter, Guard: s.Guard,
		KeyDir: filepath.Join(s.Cfg.DataDir, "ssh"), Written: s.written, Moved: s.shareMoved,
		Activity: func(userID int64, c sftpd.Client, action, p, to string, size int64) {
			s.driveAct(activity.Entry{UserID: userID, Action: action, Path: p, To: to, Size: size, Device: c.Device, IP: c.IP})
		}}
}

// handleActivity: GET /api/activity?before=&q=&action=&all=1 (all: admins)
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	q := activity.Query{UserID: u.ID, Text: r.URL.Query().Get("q"), Action: r.URL.Query().Get("action")}
	q.Before, _ = strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	q.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if r.URL.Query().Get("all") == "1" && u.IsAdmin {
		q.UserID = 0
	}
	list, err := s.Activity.List(q)
	if err != nil {
		jsonErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}
