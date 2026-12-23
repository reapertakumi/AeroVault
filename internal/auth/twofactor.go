package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"rsc.io/qr"
)

// 2-step login with an authenticator app (TOTP, RFC 6238: 6 digits, 30 s),
// one-time recovery codes, and app passwords for WebDAV clients, which cannot
// ask for a code.

const (
	totpPeriod    = 30
	recoveryCount = 10
	ticketTTL     = 5 * time.Minute
	ticketTries   = 5
)

var (
	ErrBadCode       = errors.New("that code is not right")
	ErrTicketExpired = errors.New("sign-in timed out, enter your password again")
	b32              = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// NewTOTPSecret returns a random 160-bit secret in base32, as apps expect it.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

func decodeSecret(secret string) ([]byte, error) {
	return b32.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
}

// totpAt is the 6-digit code for time step n.
func totpAt(key []byte, n int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(n))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 0x0f
	v := binary.BigEndian.Uint32(h[o:o+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

// TOTP is the code an authenticator app shows at time t.
func TOTP(secret string, t time.Time) string {
	key, err := decodeSecret(secret)
	if err != nil {
		return ""
	}
	return totpAt(key, t.Unix()/totpPeriod)
}

// matchTOTP returns the time step the code belongs to, allowing one step of
// clock drift either way, or -1.
func matchTOTP(secret, code string, t time.Time) int64 {
	key, err := decodeSecret(secret)
	code = digits(code)
	if err != nil || len(code) != 6 {
		return -1
	}
	n := t.Unix() / totpPeriod
	for _, d := range []int64{0, -1, 1} {
		if subtle.ConstantTimeCompare([]byte(totpAt(key, n+d)), []byte(code)) == 1 {
			return n + d
		}
	}
	return -1
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		if r == ' ' || r == '-' {
			return -1
		}
		return 'x'
	}, s)
}

// OTPAuthURI is what the QR code holds.
func OTPAuthURI(issuer, username, secret string) string {
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", issuer)
	v.Set("period", "30")
	v.Set("digits", "6")
	return "otpauth://totp/" + url.PathEscape(issuer+":"+username) + "?" + v.Encode()
}

// QRSVG draws text as a QR code in SVG.
func QRSVG(text string) (string, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := c.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// randomCode is groups of 4 characters that are easy to read and type.
func randomCode(groups int) string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, groups*4)
	rand.Read(b)
	var out strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	return out.String()
}

// normCode drops spaces and dashes and lower-cases, so codes can be typed
// any way.
func normCode(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, s))
}

// EnableTOTP turns on 2-step login with a secret the user has proven with a
// code, and returns fresh recovery codes. Cached WebDAV logins are dropped:
// from now on WebDAV needs an app password.
func (s *Store) EnableTOTP(userID int64, secret, code string) ([]string, error) {
	step := matchTOTP(secret, code, time.Now())
	if step < 0 {
		return nil, ErrBadCode
	}
	res, err := s.db.Exec(`UPDATE users SET totp_secret=?, totp_step=? WHERE id=?`, strings.ToUpper(secret), step, userID)
	if err := affected(res, err); err != nil {
		return nil, err
	}
	s.flushBasic()
	return s.NewRecoveryCodes(userID)
}

// DisableTOTP turns 2-step login off (and drops the recovery codes).
func (s *Store) DisableTOTP(userID int64) error {
	res, err := s.db.Exec(`UPDATE users SET totp_secret='', totp_step=0 WHERE id=?`, userID)
	if err := affected(res, err); err != nil {
		return err
	}
	s.db.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID)
	return nil
}

// NewRecoveryCodes replaces a user's recovery codes.
func (s *Store) NewRecoveryCodes(userID int64) ([]string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id=?`, userID); err != nil {
		return nil, err
	}
	codes := make([]string, recoveryCount)
	for i := range codes {
		codes[i] = randomCode(2)
		if _, err := tx.Exec(`INSERT INTO recovery_codes(user_id,code_hash) VALUES(?,?)`, userID, hashToken(normCode(codes[i]))); err != nil {
			return nil, err
		}
	}
	return codes, tx.Commit()
}

// RecoveryLeft is how many unused recovery codes a user has.
func (s *Store) RecoveryLeft(userID int64) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE user_id=?`, userID).Scan(&n)
	return n
}

// CheckCode accepts a code from the authenticator app (each one only once)
// or an unused recovery code (which is then used up).
func (s *Store) CheckCode(userID int64, code string) error {
	var secret string
	var last int64
	if err := s.db.QueryRow(`SELECT totp_secret,totp_step FROM users WHERE id=?`, userID).Scan(&secret, &last); err != nil {
		return ErrBadCode
	}
	if secret == "" {
		return nil
	}
	if step := matchTOTP(secret, code, time.Now()); step >= 0 {
		// only a newer step counts, so a code someone saw over your shoulder is useless
		res, err := s.db.Exec(`UPDATE users SET totp_step=? WHERE id=? AND totp_step<?`, step, userID, step)
		if affected(res, err) == nil {
			return nil
		}
		return ErrBadCode
	}
	if c := normCode(code); len(c) == 8 {
		res, err := s.db.Exec(`DELETE FROM recovery_codes WHERE user_id=? AND code_hash=?`, userID, hashToken(c))
		if affected(res, err) == nil {
			return nil
		}
	}
	return ErrBadCode
}

type pendingLogin struct {
	userID  int64
	expires time.Time
	tries   int
}

// StartSecondStep remembers that the password was right and returns the
// ticket the code must come with.
func (s *Store) StartSecondStep(userID int64) string {
	b := make([]byte, 24)
	rand.Read(b)
	t := hex.EncodeToString(b)
	now := time.Now()
	s.pendingMu.Lock()
	for k, p := range s.pending {
		if now.After(p.expires) {
			delete(s.pending, k)
		}
	}
	s.pending[t] = &pendingLogin{userID: userID, expires: now.Add(ticketTTL)}
	s.pendingMu.Unlock()
	return t
}

// FinishSecondStep checks the code for a ticket. A ticket allows a few tries.
// A wrong code is recorded in the user's sign-in history.
func (s *Store) FinishSecondStep(ticket, code string, c Client) (*User, error) {
	s.pendingMu.Lock()
	p, ok := s.pending[ticket]
	if ok && (time.Now().After(p.expires) || p.tries >= ticketTries) {
		delete(s.pending, ticket)
		ok = false
	}
	if ok {
		p.tries++
	}
	s.pendingMu.Unlock()
	if !ok {
		return nil, ErrTicketExpired
	}
	if err := s.CheckCode(p.userID, code); err != nil {
		s.RecordLogin(p.userID, c, "2fa", false, "wrong code")
		return nil, err
	}
	s.pendingMu.Lock()
	delete(s.pending, ticket)
	s.pendingMu.Unlock()
	return s.GetUser(p.userID)
}

// ---- app passwords ----

type AppPassword struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
	LastUsed  int64  `json:"lastUsed"`
	LastIP    string `json:"lastIp"`
}

// CreateAppPassword makes a new random password for one app or device. The
// password itself is shown once; only its hash is kept.
func (s *Store) CreateAppPassword(userID int64, name string) (string, *AppPassword, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 64 {
		return "", nil, errors.New("give it a name of up to 64 characters, like \"Laptop\" or \"PhotoSync\"")
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM app_passwords WHERE user_id=?`, userID).Scan(&n)
	if n >= 50 {
		return "", nil, errors.New("you have 50 app passwords; delete some first")
	}
	pw := randomCode(4)
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO app_passwords(user_id,name,hash,created_at) VALUES(?,?,?,?)`, userID, name, hashToken(normCode(pw)), now)
	if err != nil {
		return "", nil, err
	}
	id, _ := res.LastInsertId()
	return pw, &AppPassword{ID: id, Name: name, CreatedAt: now}, nil
}

func (s *Store) ListAppPasswords(userID int64) ([]AppPassword, error) {
	rows, err := s.db.Query(`SELECT id,name,created_at,last_used,last_ip FROM app_passwords WHERE user_id=? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AppPassword{}
	for rows.Next() {
		var a AppPassword
		if err := rows.Scan(&a.ID, &a.Name, &a.CreatedAt, &a.LastUsed, &a.LastIP); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAppPassword(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM app_passwords WHERE user_id=? AND id=?`, userID, id)
	s.flushBasic()
	return affected(res, err)
}

// IsAppPassword reports whether password is one of username's app passwords.
func (s *Store) IsAppPassword(username, password, ip string) bool {
	_, err := s.appPasswordUser(username, password, ip)
	return err == nil
}

func (s *Store) appPasswordUser(username, password, ip string) (*User, error) {
	c := normCode(password)
	if len(c) != 16 {
		return nil, ErrInvalidLogin
	}
	var id, userID int64
	err := s.db.QueryRow(`SELECT a.id,a.user_id FROM app_passwords a JOIN users u ON u.id=a.user_id
		WHERE a.hash=? AND u.username=?`, hashToken(c), strings.TrimSpace(username)).Scan(&id, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrInvalidLogin
	}
	if err != nil {
		return nil, err
	}
	s.db.Exec(`UPDATE app_passwords SET last_used=?,last_ip=? WHERE id=?`, time.Now().Unix(), ip, id)
	return s.GetUser(userID)
}
