// Package auth handles users, password hashing, sessions and login throttling.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

const SessionTTL = 30 * 24 * time.Hour

var (
	ErrInvalidLogin = errors.New("invalid username or password")
	ErrUserExists   = errors.New("username already exists")
	ErrNotFound     = errors.New("not found")
	usernameRe      = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,32}$`)
)

type User struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	IsAdmin    bool   `json:"isAdmin"`
	QuotaBytes int64  `json:"quotaBytes"`
	CreatedAt  int64  `json:"createdAt"`
}

type Store struct {
	db *sql.DB

	dummyOnce sync.Once
	dummyHash string

	basicMu    sync.Mutex
	basicCache map[[32]byte]basicEntry
}

type basicEntry struct {
	userID  int64
	expires time.Time
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db, basicCache: map[[32]byte]basicEntry{}}
}

func ValidateUsername(u string) error {
	if !usernameRe.MatchString(u) {
		return errors.New("username must be 2-32 chars: letters, digits, . _ -")
	}
	return nil
}

func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(username, password string, admin bool, quota int64) (*User, error) {
	username = strings.TrimSpace(username)
	if err := ValidateUsername(username); err != nil {
		return nil, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	h, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO users(username,password_hash,is_admin,quota_bytes,created_at) VALUES(?,?,?,?,?)`,
		username, h, admin, quota, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, ErrUserExists
		}
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, Username: username, IsAdmin: admin, QuotaBytes: quota, CreatedAt: now}, nil
}

const userCols = `id,username,is_admin,quota_bytes,created_at`

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	u := &User{}
	if err := row.Scan(&u.ID, &u.Username, &u.IsAdmin, &u.QuotaBytes, &u.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return u, nil
}

func (s *Store) GetUser(id int64) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users WHERE id=?`, id))
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT ` + userCols + ` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(id int64, admin bool, quota int64) error {
	res, err := s.db.Exec(`UPDATE users SET is_admin=?, quota_bytes=? WHERE id=?`, admin, quota, id)
	return affected(res, err)
}

func (s *Store) DeleteUser(id int64) error {
	res, err := s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	s.flushBasic()
	return affected(res, err)
}

func (s *Store) CountAdmins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE is_admin=1`).Scan(&n)
	return n, err
}

// SetPassword changes a password and revokes all of the user's sessions.
func (s *Store) SetPassword(id int64, password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, h, id)
	if err := affected(res, err); err != nil {
		return err
	}
	s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	s.flushBasic()
	return nil
}

// Authenticate checks credentials. Unknown users still cost one hash, so
// response time does not reveal which usernames exist.
func (s *Store) Authenticate(username, password string) (*User, error) {
	var hash string
	var id int64
	err := s.db.QueryRow(`SELECT id,password_hash FROM users WHERE username=?`, strings.TrimSpace(username)).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		s.dummyOnce.Do(func() { s.dummyHash, _ = HashPassword("dummy-password") })
		VerifyPassword(password, s.dummyHash)
		return nil, ErrInvalidLogin
	}
	if err != nil {
		return nil, err
	}
	ok, err := VerifyPassword(password, hash)
	if err != nil || !ok {
		return nil, ErrInvalidLogin
	}
	return s.GetUser(id)
}

// AuthenticateBasic is Authenticate with a 5-minute in-memory cache, used by
// WebDAV clients that send credentials on every request.
func (s *Store) AuthenticateBasic(username, password string) (*User, error) {
	key := sha256.Sum256([]byte(strings.ToLower(username) + "\x00" + password))
	s.basicMu.Lock()
	e, ok := s.basicCache[key]
	s.basicMu.Unlock()
	if ok && time.Now().Before(e.expires) {
		if u, err := s.GetUser(e.userID); err == nil {
			return u, nil
		}
	}
	u, err := s.Authenticate(username, password)
	if err != nil {
		return nil, err
	}
	s.basicMu.Lock()
	if len(s.basicCache) > 1000 {
		s.basicCache = map[[32]byte]basicEntry{}
	}
	s.basicCache[key] = basicEntry{userID: u.ID, expires: time.Now().Add(5 * time.Minute)}
	s.basicMu.Unlock()
	return u, nil
}

func (s *Store) flushBasic() {
	s.basicMu.Lock()
	s.basicCache = map[[32]byte]basicEntry{}
	s.basicMu.Unlock()
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// CreateSession returns a new random session token (only its hash is stored).
func (s *Store) CreateSession(userID int64) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b)
	now := time.Now()
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash,user_id,expires_at,created_at) VALUES(?,?,?,?)`,
		hashToken(tok), userID, now.Add(SessionTTL).Unix(), now.Unix())
	return tok, err
}

func (s *Store) SessionUser(tok string) (*User, error) {
	if tok == "" {
		return nil, ErrNotFound
	}
	return scanUser(s.db.QueryRow(`SELECT u.id,u.username,u.is_admin,u.quota_bytes,u.created_at
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.expires_at>?`,
		hashToken(tok), time.Now().Unix()))
}

func (s *Store) DeleteSession(tok string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash=?`, hashToken(tok))
	return err
}

func (s *Store) PurgeExpiredSessions() {
	s.db.Exec(`DELETE FROM sessions WHERE expires_at<=?`, time.Now().Unix())
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Prefs returns a user's saved settings (theme, accent, ...) as a JSON object.
func (s *Store) Prefs(userID int64) (string, error) {
	var p string
	err := s.db.QueryRow(`SELECT prefs FROM users WHERE id=?`, userID).Scan(&p)
	return p, err
}

// SetPrefs stores a user's settings. The caller validates the JSON.
func (s *Store) SetPrefs(userID int64, prefs string) error {
	_, err := s.db.Exec(`UPDATE users SET prefs=? WHERE id=?`, prefs, userID)
	return err
}
