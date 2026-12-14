// Package autosort keeps a user's rules for tidying folders by themselves,
// like "PDFs that land in /Downloads go to /Documents/PDFs/{year}". Rules
// only act when the user has turned auto-sort on (it is off at first).
package autosort

import (
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"
)

var ErrNotFound = errors.New("rule not found")

type Rule struct {
	ID       int64    `json:"id"`
	Folder   string   `json:"folder"`
	Exts     []string `json:"exts"`
	Contains string   `json:"contains"`
	Dest     string   `json:"dest"`
	Enabled  bool     `json:"enabled"`
	Moved    int64    `json:"moved"`
}

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

// NormExts turns "pdf, .JPG jpeg" into [pdf jpg jpeg].
func NormExts(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		for _, e := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			e = strings.ToLower(strings.TrimLeft(e, "."))
			if e != "" && len(e) <= 16 && !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	return out
}

// Check validates a rule (paths already cleaned by the caller).
func (r *Rule) Check() error {
	r.Exts = NormExts(r.Exts)
	r.Contains = strings.TrimSpace(r.Contains)
	if len(r.Exts) == 0 && r.Contains == "" {
		return errors.New("say which files: give file types, or a word in the name")
	}
	if len(r.Contains) > 100 || len(r.Exts) > 40 {
		return errors.New("the rule is too long")
	}
	if r.Folder == "" || r.Dest == "" {
		return errors.New("choose both folders")
	}
	if Expand(r.Dest, time.Now()) == r.Folder {
		return errors.New("the files would stay where they are: choose another folder to move them to")
	}
	return nil
}

// Expand fills {year}, {month} and {day} in a destination from a date.
func Expand(dest string, t time.Time) string {
	return strings.NewReplacer("{year}", fmt.Sprintf("%04d", t.Year()), "{month}", fmt.Sprintf("%02d", int(t.Month())),
		"{day}", fmt.Sprintf("%02d", t.Day())).Replace(dest)
}

func fold(s string) string { return strings.ToLower(s) }

// Matches reports whether a file name is one the rule moves.
func (r *Rule) Matches(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return false // hidden and Office lock files
	}
	if len(r.Exts) > 0 {
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		ok := false
		for _, e := range r.Exts {
			ok = ok || e == ext
		}
		if !ok {
			return false
		}
	}
	return r.Contains == "" || strings.Contains(fold(name), fold(r.Contains))
}

func (s *Store) Enabled(userID int64) bool {
	var on bool
	s.db.QueryRow(`SELECT enabled FROM sort_settings WHERE user_id=?`, userID).Scan(&on)
	return on
}

func (s *Store) SetEnabled(userID int64, on bool) error {
	_, err := s.db.Exec(`INSERT INTO sort_settings(user_id,enabled) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled`, userID, on)
	return err
}

func scan(rows *sql.Rows) ([]Rule, error) {
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var exts string
		if err := rows.Scan(&r.ID, &r.Folder, &exts, &r.Contains, &r.Dest, &r.Enabled, &r.Moved); err != nil {
			return nil, err
		}
		r.Exts = NormExts([]string{exts})
		if r.Exts == nil {
			r.Exts = []string{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const cols = `id, folder, exts, contains, dest, enabled, moved`

// List returns the user's rules in the order they are tried.
func (s *Store) List(userID int64) ([]Rule, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM sort_rules WHERE user_id=? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

// For returns the enabled rules watching one folder.
func (s *Store) For(userID int64, folder string) []Rule {
	rows, err := s.db.Query(`SELECT `+cols+` FROM sort_rules WHERE user_id=? AND folder=? AND enabled=1 ORDER BY id`, userID, folder)
	if err != nil {
		return nil
	}
	out, _ := scan(rows)
	return out
}

func (s *Store) Get(userID, id int64) (Rule, error) {
	rows, err := s.db.Query(`SELECT `+cols+` FROM sort_rules WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return Rule{}, err
	}
	out, err := scan(rows)
	if err != nil {
		return Rule{}, err
	}
	if len(out) == 0 {
		return Rule{}, ErrNotFound
	}
	return out[0], nil
}

func (s *Store) Count(userID int64) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sort_rules WHERE user_id=?`, userID).Scan(&n)
	return n
}

func (s *Store) Create(userID int64, r Rule) (Rule, error) {
	if err := r.Check(); err != nil {
		return r, err
	}
	res, err := s.db.Exec(`INSERT INTO sort_rules(user_id,folder,exts,contains,dest,enabled) VALUES(?,?,?,?,?,?)`,
		userID, r.Folder, strings.Join(r.Exts, ","), r.Contains, r.Dest, r.Enabled)
	if err != nil {
		return r, err
	}
	r.ID, _ = res.LastInsertId()
	return r, nil
}

func (s *Store) Update(userID int64, r Rule) error {
	if err := r.Check(); err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE sort_rules SET folder=?, exts=?, contains=?, dest=?, enabled=? WHERE id=? AND user_id=?`,
		r.Folder, strings.Join(r.Exts, ","), r.Contains, r.Dest, r.Enabled, r.ID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Delete(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM sort_rules WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Count a file the rule moved.
func (s *Store) Moved(id int64) {
	s.db.Exec(`UPDATE sort_rules SET moved=moved+1 WHERE id=?`, id)
}

// Move keeps rules pointing at their folders when those are moved or renamed.
func (s *Store) Move(userID int64, from, to string) {
	if from == to || from == "/" {
		return
	}
	for _, col := range []string{"folder", "dest"} {
		s.db.Exec(`UPDATE sort_rules SET `+col+` = ? || substr(`+col+`, length(?)+1)
			WHERE user_id=? AND (`+col+`=? OR substr(`+col+`, 1, length(?)+1) = ? || '/')`, to, from, userID, from, from, from)
	}
}
