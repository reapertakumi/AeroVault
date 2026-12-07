package files

import (
	"database/sql"
	"regexp"
	"strings"
)

// Style is a folder's chosen color and icon. Empty fields mean "automatic".
type Style struct {
	Color string `json:"color,omitempty"`
	Icon  string `json:"icon,omitempty"`
}

var (
	colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	iconRe  = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

// Valid reports whether the style's fields are empty or well-formed.
func (st Style) Valid() bool {
	return (st.Color == "" || colorRe.MatchString(st.Color)) && (st.Icon == "" || iconRe.MatchString(st.Icon))
}

// Styles stores folder colors and icons by user and path. Rows follow a
// folder when it is renamed or moved (web or WebDAV) and when it goes to the
// trash and comes back.
type Styles struct{ db *sql.DB }

func NewStyles(db *sql.DB) *Styles { return &Styles{db: db} }

func likePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.TrimSuffix(p, "/")) + `/%`
}

// Children returns the styles of the direct subfolders of dir, by name.
func (s *Styles) Children(userID int64, dir string) map[string]Style {
	out := map[string]Style{}
	rows, err := s.db.Query(`SELECT path,color,icon FROM folder_style WHERE user_id=? AND path LIKE ? ESCAPE '\'`, userID, likePrefix(dir))
	if err != nil {
		return out
	}
	defer rows.Close()
	base := strings.TrimSuffix(dir, "/") + "/"
	for rows.Next() {
		var p string
		var st Style
		if rows.Scan(&p, &st.Color, &st.Icon) == nil {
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
		_, err := s.db.Exec(`DELETE FROM folder_style WHERE user_id=? AND path=?`, userID, path)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO folder_style(user_id,path,color,icon) VALUES(?,?,?,?)
		ON CONFLICT(user_id,path) DO UPDATE SET color=excluded.color, icon=excluded.icon`, userID, path, st.Color, st.Icon)
	return err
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
