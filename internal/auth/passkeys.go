package auth

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkey is a stored WebAuthn credential.
type Passkey struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	LastUsed  int64  `json:"lastUsed"`
}

// WebUser adapts a User and their passkeys to what the webauthn library wants.
type WebUser struct {
	*User
	Creds []webauthn.Credential
}

func (u *WebUser) WebAuthnID() []byte                         { return []byte("av-" + strconv.FormatInt(u.ID, 10)) }
func (u *WebUser) WebAuthnName() string                       { return u.Username }
func (u *WebUser) WebAuthnDisplayName() string                { return u.Username }
func (u *WebUser) WebAuthnCredentials() []webauthn.Credential { return u.Creds }

// UserIDFromHandle reads the user id back from a WebAuthn user handle.
func UserIDFromHandle(h []byte) int64 {
	s, ok := strings.CutPrefix(string(h), "av-")
	if !ok {
		return 0
	}
	id, _ := strconv.ParseInt(s, 10, 64)
	return id
}

// WebUser loads a user with their passkeys.
func (s *Store) WebUser(userID int64) (*WebUser, error) {
	u, err := s.GetUser(userID)
	if err != nil {
		return nil, err
	}
	wu := &WebUser{User: u}
	rows, err := s.db.Query(`SELECT data FROM passkeys WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		var c webauthn.Credential
		if rows.Scan(&d) == nil && json.Unmarshal([]byte(d), &c) == nil {
			wu.Creds = append(wu.Creds, c)
		}
	}
	return wu, rows.Err()
}

func (s *Store) AddPasskey(userID int64, name string, c *webauthn.Credential) error {
	d, _ := json.Marshal(c)
	_, err := s.db.Exec(`INSERT INTO passkeys(user_id, cred_id, data, name, created_at) VALUES(?,?,?,?,?)`,
		userID, c.ID, string(d), name, time.Now().Unix())
	return err
}

// UsedPasskey saves the credential's new sign counter after a sign-in.
func (s *Store) UsedPasskey(userID int64, c *webauthn.Credential) {
	d, _ := json.Marshal(c)
	s.db.Exec(`UPDATE passkeys SET data=?, last_used=? WHERE user_id=? AND cred_id=?`, string(d), time.Now().Unix(), userID, c.ID)
}

func (s *Store) ListPasskeys(userID int64) ([]Passkey, error) {
	rows, err := s.db.Query(`SELECT id, name, created_at, last_used FROM passkeys WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt, &p.LastUsed); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeletePasskey(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM passkeys WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
