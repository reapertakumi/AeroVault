package auth

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

// Devices and sessions: every signed-in browser or app is a session that
// remembers where it was last used from, and sign-ins (good and bad) are
// kept in a short history per user.

// touchEvery limits how often a session's "last seen" is written: not on
// every request.
const touchEvery = time.Minute

type Session struct {
	ID        int64  `json:"id"`
	Device    string `json:"device"`
	App       bool   `json:"app"`
	Phone     bool   `json:"phone"`
	IP        string `json:"ip"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
	Current   bool   `json:"current"`
}

type LoginEvent struct {
	At     int64  `json:"at"`
	IP     string `json:"ip"`
	Device string `json:"device"`
	Method string `json:"method"` // web, 2fa, webdav
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Client is where a request comes from.
type Client struct {
	IP        string
	UserAgent string
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// CreateSession returns a new random session token (only its hash is stored).
func (s *Store) CreateSession(userID int64, c Client) (string, error) {
	tok := randomHex(32)
	now := time.Now()
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at,ip,user_agent,last_seen) VALUES(?,?,?,?,?,?,?)`,
		hashToken(tok), userID, now.Add(SessionTTL).Unix(), now.Unix(), c.IP, clip(c.UserAgent, 400), now.Unix())
	return tok, err
}

// SessionUser returns the user a session token belongs to. A session in
// use is kept alive: it expires SessionTTL after it was last used.
func (s *Store) SessionUser(tok string, c Client) (*User, error) {
	if tok == "" {
		return nil, ErrNotFound
	}
	h := hashToken(tok)
	now := time.Now()
	var lastSeen int64
	u := &User{}
	err := s.db.QueryRow(`SELECT u.id,u.username,u.is_admin,u.quota_bytes,u.created_at,u.totp_secret<>'',s.last_seen
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.expires_at>?`, h, now.Unix()).
		Scan(&u.ID, &u.Username, &u.IsAdmin, &u.QuotaBytes, &u.CreatedAt, &u.TwoFactor, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if now.Unix()-lastSeen >= int64(touchEvery.Seconds()) {
		s.db.Exec(`UPDATE sessions SET last_seen=?,expires_at=?,ip=?,user_agent=? WHERE token_hash=?`,
			now.Unix(), now.Add(SessionTTL).Unix(), c.IP, clip(c.UserAgent, 400), h)
	}
	return u, nil
}

// ListSessions lists a user's signed-in browsers and apps, most recently
// used first. current is the token of the asking browser.
func (s *Store) ListSessions(userID int64, current string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT rowid,token_hash,ip,user_agent,created_at,last_seen FROM sessions
		WHERE user_id=? AND expires_at>? ORDER BY last_seen DESC`, userID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cur := hashToken(current)
	out := []Session{}
	for rows.Next() {
		var x Session
		var h, ua string
		if err := rows.Scan(&x.ID, &h, &x.IP, &ua, &x.CreatedAt, &x.LastSeen); err != nil {
			return nil, err
		}
		x.Device, x.App = DeviceName(ua), isApp(ua)
		x.Phone = strings.Contains(ua, "Android") || strings.Contains(ua, "iPhone") || strings.Contains(ua, "iPad") || strings.Contains(ua, "Mobile")
		x.Current = h == cur
		out = append(out, x)
	}
	return out, rows.Err()
}

// EndSession signs one of the user's sessions out.
func (s *Store) EndSession(userID, id int64) error {
	return affected(s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND rowid=?`, userID, id))
}

// EndOtherSessions signs the user out everywhere except this browser.
func (s *Store) EndOtherSessions(userID int64, current string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, userID, hashToken(current))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// UserID returns the id of a username, or 0.
func (s *Store) UserID(username string) int64 {
	var id int64
	s.db.QueryRow(`SELECT id FROM users WHERE username=?`, strings.TrimSpace(username)).Scan(&id)
	return id
}

const historyKeep = 300

// RecordLogin adds a sign-in attempt to the user's history.
func (s *Store) RecordLogin(userID int64, c Client, method string, ok bool, detail string) {
	if userID == 0 {
		return
	}
	if s.OnLogin != nil {
		newDevice := false
		if ok {
			var n int
			s.db.QueryRow(`SELECT COUNT(*) FROM login_events WHERE user_id=? AND ok=1 AND user_agent=?`, userID, clip(c.UserAgent, 400)).Scan(&n)
			newDevice = n == 0
		}
		go s.OnLogin(userID, c, method, ok, newDevice)
	}
	s.db.Exec(`INSERT INTO login_events(user_id,at,ip,user_agent,method,ok,detail) VALUES(?,?,?,?,?,?,?)`,
		userID, time.Now().Unix(), c.IP, clip(c.UserAgent, 400), method, ok, detail)
	s.db.Exec(`DELETE FROM login_events WHERE user_id=? AND id<=(SELECT id FROM login_events WHERE user_id=? ORDER BY id DESC LIMIT 1 OFFSET ?)`,
		userID, userID, historyKeep)
}

// LoginHistory returns the newest sign-in attempts.
func (s *Store) LoginHistory(userID int64, limit int) ([]LoginEvent, error) {
	rows, err := s.db.Query(`SELECT at,ip,user_agent,method,ok,detail FROM login_events WHERE user_id=? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LoginEvent{}
	for rows.Next() {
		var e LoginEvent
		var ua string
		if err := rows.Scan(&e.At, &e.IP, &ua, &e.Method, &e.OK, &e.Detail); err != nil {
			return nil, err
		}
		e.Device = DeviceName(ua)
		out = append(out, e)
	}
	return out, rows.Err()
}

// FailedSinceLastLogin counts failed attempts after the sign-in before the
// newest one: what happened while the user was away.
func (s *Store) FailedSinceLastLogin(userID int64) int {
	var since int64
	s.db.QueryRow(`SELECT at FROM login_events WHERE user_id=? AND ok=1 AND method IN ('web','2fa','passkey') ORDER BY id DESC LIMIT 1 OFFSET 1`, userID).Scan(&since)
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM login_events WHERE user_id=? AND ok=0 AND at>=?`, userID, since).Scan(&n)
	return n
}

var (
	reAppVer  = regexp.MustCompile(`AeroVault-Android/([0-9.]+)`)
	reAndroid = regexp.MustCompile(`Android [0-9.]+; ([^;)]+?)(?: Build/[^;)]*)?\)`)
)

func isApp(ua string) bool { return strings.Contains(ua, "AeroVault-Android") }

// DeviceName turns a User-Agent into words like "Chrome on Windows" or
// "AeroVault app on Pixel 8".
func DeviceName(ua string) string {
	if ua == "" {
		return "Unknown device"
	}
	os := ""
	switch {
	case strings.Contains(ua, "Android"):
		os = "Android"
		if m := reAndroid.FindStringSubmatch(ua); m != nil && m[1] != "K" && !strings.HasPrefix(m[1], "wv") {
			os = strings.TrimSpace(m[1]) // the phone model, when the browser tells it
		}
	case strings.Contains(ua, "iPhone"):
		os = "iPhone"
	case strings.Contains(ua, "iPad"):
		os = "iPad"
	case strings.Contains(ua, "Windows"):
		os = "Windows"
	case strings.Contains(ua, "Mac OS X"), strings.Contains(ua, "Macintosh"):
		os = "Mac"
	case strings.Contains(ua, "CrOS"):
		os = "Chromebook"
	case strings.Contains(ua, "Linux"):
		os = "Linux"
	}
	app := ""
	switch {
	case isApp(ua):
		app = "AeroVault app"
	case strings.Contains(ua, "Edg/"):
		app = "Edge"
	case strings.Contains(ua, "OPR/"):
		app = "Opera"
	case strings.Contains(ua, "SamsungBrowser"):
		app = "Samsung Internet"
	case strings.Contains(ua, "Firefox/"):
		app = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		app = "Chrome"
	case strings.Contains(ua, "Safari/"):
		app = "Safari"
	case strings.HasPrefix(ua, "rclone/"):
		app = "rclone"
	case strings.Contains(ua, "Microsoft-WebDAV"):
		app = "Windows Explorer"
	case strings.Contains(ua, "WebDAVFS"), strings.Contains(ua, "WebDAVLib"):
		app = "Finder"
	case strings.HasPrefix(ua, "curl/"):
		app = "curl"
	}
	switch {
	case app != "" && os != "":
		return app + " on " + os
	case app != "":
		return app
	case os != "":
		return os
	}
	return clip(ua, 40)
}
