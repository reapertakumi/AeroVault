// Package shares stores share links (anyone with the link can view or
// download), file requests (anyone with the link can upload into a folder)
// and folders shared with another user of the vault.
package shares

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

const (
	KindLink    = "link"
	KindRequest = "request"
	KindUser    = "user"
)

var ErrNotFound = errors.New("share not found")

type Share struct {
	ID           int64  `json:"id"`
	Token        string `json:"token"`
	UserID       int64  `json:"-"`
	Owner        string `json:"owner,omitempty"`
	Path         string `json:"path"`
	IsDir        bool   `json:"isDir"`
	Kind         string `json:"kind"`
	ToUser       int64  `json:"toUser,omitempty"`
	ToName       string `json:"toName,omitempty"`
	CanWrite     bool   `json:"canWrite"`
	PasswordHash string `json:"-"`
	HasPassword  bool   `json:"hasPassword"`
	ExpiresAt    int64  `json:"expiresAt"`
	MaxDownloads int64  `json:"maxDownloads"`
	Downloads    int64  `json:"downloads"`
	Views        int64  `json:"views"`
	Uploads      int64  `json:"uploads"`
	Note         string `json:"note"`
	CreatedAt    int64  `json:"createdAt"`
	LastAccess   int64  `json:"lastAccess"`
}

// Expired reports whether the share's date passed or its downloads ran out.
func (s *Share) Expired(now time.Time) bool {
	return (s.ExpiresAt > 0 && now.Unix() >= s.ExpiresAt) ||
		(s.MaxDownloads > 0 && s.Downloads >= s.MaxDownloads)
}

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

func newToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (st *Store) Create(s *Share) error {
	s.Token = newToken()
	s.CreatedAt = time.Now().Unix()
	var to any
	if s.ToUser != 0 {
		to = s.ToUser
	}
	res, err := st.db.Exec(`INSERT INTO shares(token, user_id, path, is_dir, kind, to_user, can_write, password_hash, expires_at, max_downloads, note, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, s.Token, s.UserID, s.Path, s.IsDir, s.Kind, to, s.CanWrite, s.PasswordHash, s.ExpiresAt, s.MaxDownloads, s.Note, s.CreatedAt)
	if err != nil {
		return err
	}
	s.ID, _ = res.LastInsertId()
	s.HasPassword = s.PasswordHash != ""
	return nil
}

const cols = `s.id, s.token, s.user_id, o.username, s.path, s.is_dir, s.kind, COALESCE(s.to_user, 0), COALESCE(t.username, ''),
	s.can_write, s.password_hash, s.expires_at, s.max_downloads, s.downloads, s.views, s.uploads, s.note, s.created_at, s.last_access
	FROM shares s JOIN users o ON o.id = s.user_id LEFT JOIN users t ON t.id = s.to_user`

func scan(rows interface{ Scan(...any) error }) (*Share, error) {
	var s Share
	err := rows.Scan(&s.ID, &s.Token, &s.UserID, &s.Owner, &s.Path, &s.IsDir, &s.Kind, &s.ToUser, &s.ToName,
		&s.CanWrite, &s.PasswordHash, &s.ExpiresAt, &s.MaxDownloads, &s.Downloads, &s.Views, &s.Uploads, &s.Note, &s.CreatedAt, &s.LastAccess)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	s.HasPassword = s.PasswordHash != ""
	return &s, err
}

func (st *Store) list(where string, args ...any) ([]Share, error) {
	rows, err := st.db.Query(`SELECT `+cols+` WHERE `+where+` ORDER BY s.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Share{}
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// ByToken finds a share by its link token.
func (st *Store) ByToken(tok string) (*Share, error) {
	if tok == "" || len(tok) > 64 {
		return nil, ErrNotFound
	}
	return scan(st.db.QueryRow(`SELECT `+cols+` WHERE s.token = ?`, tok))
}

// Owned lists the shares a user made.
func (st *Store) Owned(userID int64) ([]Share, error) { return st.list(`s.user_id = ?`, userID) }

// WithMe lists the folders and files other users shared with a user.
func (st *Store) WithMe(userID int64) ([]Share, error) {
	return st.list(`s.to_user = ? AND s.kind = 'user'`, userID)
}

// Delete removes one of the user's shares.
func (st *Store) Delete(userID, id int64) (*Share, error) {
	s, err := scan(st.db.QueryRow(`SELECT `+cols+` WHERE s.id = ? AND (s.user_id = ? OR s.to_user = ?)`, id, userID, userID))
	if err != nil {
		return nil, err
	}
	_, err = st.db.Exec(`DELETE FROM shares WHERE id = ?`, id)
	return s, err
}

// Update changes the settings of one of the user's shares.
func (st *Store) Update(userID, id int64, canWrite bool, expiresAt, maxDownloads int64, note string, passwordHash *string) error {
	q := `UPDATE shares SET can_write=?, expires_at=?, max_downloads=?, note=?`
	args := []any{canWrite, expiresAt, maxDownloads, note}
	if passwordHash != nil {
		q += `, password_hash=?`
		args = append(args, *passwordHash)
	}
	res, err := st.db.Exec(q+` WHERE id=? AND user_id=?`, append(args, id, userID)...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TakeDownload counts one download, unless the limit is already reached.
func (st *Store) TakeDownload(id int64) bool {
	res, err := st.db.Exec(`UPDATE shares SET downloads = downloads + 1, last_access = ? WHERE id = ? AND (max_downloads = 0 OR downloads < max_downloads)`, time.Now().Unix(), id)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// Count adds to a share's counters ("views", "downloads" or "uploads").
func (st *Store) Count(id int64, field string) {
	switch field {
	case "views", "downloads", "uploads":
		st.db.Exec(`UPDATE shares SET `+field+` = `+field+` + 1, last_access = ? WHERE id = ?`, time.Now().Unix(), id)
	}
}

func likePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.TrimSuffix(p, "/")) + `/%`
}

// Move makes shares of from (or anything inside it) follow it to to.
func (st *Store) Move(userID int64, from, to string) {
	if from == to || from == "/" || from == "" {
		return
	}
	st.db.Exec(`UPDATE shares SET path = ? || substr(path, length(?)+1)
		WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
}

// Gone removes the shares of path (and anything inside it), which was deleted.
func (st *Store) Gone(userID int64, p string) {
	if p == "/" || p == "" {
		return
	}
	st.db.Exec(`DELETE FROM shares WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, userID, p, likePrefix(p))
}
