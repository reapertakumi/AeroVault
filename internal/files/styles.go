package files

import (
	"database/sql"
	"regexp"
	"strings"
)

// Style is a folder's chosen color and icon. Empty fields mean "automatic".
type Style struct {
	Color   string `json:"color,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Starred bool   `json:"-"`
}

var (
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	iconRe  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

// Valid reports whether the style's fields are empty or well-formed.
func (st Style) Valid() bool {
	return (st.Color == "" || colorRe.MatchString(st.Color)) && (st.Icon == "" || iconRe.MatchString(st.Icon))
}

// Styles stores folder colors and icons, and stars (files and folders), by
// user and path. Rows follow a
// folder when it is renamed or moved (web or WebDAV) and when it goes to the
// trash and comes back.
type Styles struct{ db *sql.DB }

func NewStyles(db *sql.DB) *Styles { return &Styles{db: db} }

func likePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.TrimSuffix(p, "/")) + `/%`
}

// Children returns the styles and stars of the direct children of dir, by name.
func (s *Styles) Children(userID int64, dir string) map[string]Style {
	out := map[string]Style{}
	rows, err := s.db.Query(`SELECT path,color,icon,starred FROM folder_style WHERE user_id=? AND path LIKE ? ESCAPE '\'`, userID, likePrefix(dir))
	if err != nil {
		return out
	}
	defer rows.Close()
	base := strings.TrimSuffix(dir, "/") + "/"
	for rows.Next() {
		var p string
		var st Style
		if rows.Scan(&p, &st.Color, &st.Icon, &st.Starred) == nil {
			if name := strings.TrimPrefix(p, base); !strings.Contains(name, "/") {
				out[name] = st
			}
		}
	}
	return out
}

// Set stores a folder's style; an empty style removes it.
func (s *Styles) Set(userID int64, path string, st Style) error {
	if st.Color == "" && st.Icon == "" {
		_, err := s.db.Exec(`UPDATE folder_style SET color='', icon='' WHERE user_id=? AND path=?`, userID, path)
		s.prune(userID, path)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO folder_style(user_id,path,color,icon) VALUES(?,?,?,?)
		ON CONFLICT(user_id,path) DO UPDATE SET color=excluded.color, icon=excluded.icon`, userID, path, st.Color, st.Icon)
	return err
}

// prune drops a row that no longer holds anything.
func (s *Styles) prune(userID int64, path string) {
	s.db.Exec(`DELETE FROM folder_style WHERE user_id=? AND path=? AND color='' AND icon='' AND starred=0`, userID, path)
}

// SetStar stars or unstars a file or folder.
func (s *Styles) SetStar(userID int64, path string, on bool) error {
	if !on {
		_, err := s.db.Exec(`UPDATE folder_style SET starred=0 WHERE user_id=? AND path=?`, userID, path)
		s.prune(userID, path)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO folder_style(user_id,path,starred) VALUES(?,?,1)
		ON CONFLICT(user_id,path) DO UPDATE SET starred=1`, userID, path)
	return err
}

// Starred lists a user's starred paths (not those in the trash) with their
// styles, oldest star first.
func (s *Styles) Starred(userID int64) (map[string]Style, []string) {
	rows, err := s.db.Query(`SELECT path,color,icon FROM folder_style WHERE user_id=? AND starred=1 AND path LIKE '/%' ORDER BY rowid`, userID)
	m := map[string]Style{}
	var order []string
	if err != nil {
		return m, order
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		st := Style{Starred: true}
		if rows.Scan(&p, &st.Color, &st.Icon) == nil {
			m[p] = st
			order = append(order, p)
		}
	}
	return m, order
}

// Move re-keys the styles of from and everything below it to to.
func (s *Styles) Move(userID int64, from, to string) error {
	if from == to || from == "/" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE OR REPLACE folder_style SET path = ? || substr(path, length(?)+1)
		WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
	return err
}

// Delete removes the styles of path and everything below it.
func (s *Styles) Delete(userID int64, path string) error {
	_, err := s.db.Exec(`DELETE FROM folder_style WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, userID, path, likePrefix(path))
	return err
}
