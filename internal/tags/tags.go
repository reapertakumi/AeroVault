// Package tags keeps a user's own labels (like "Taxes" or "Kids") on files
// and folders. Tags follow an item when it is moved or renamed.
package tags

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
)

var (
	ErrNotFound = errors.New("tag not found")
	ErrName     = errors.New("give the tag a name (up to 40 characters)")
	ErrExists   = errors.New("you already have a tag with this name")
	colorRe     = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

type Tag struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
	Count int    `json:"count"`
}

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

func likePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.TrimSuffix(p, "/")) + `/%`
}

func check(name, color string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || len([]rune(name)) > 40 {
		return "", ErrName
	}
	if color != "" && !colorRe.MatchString(color) {
		return "", errors.New("bad colour")
	}
	return name, nil
}

// List returns the user's tags by name, with how many items carry each.
func (s *Store) List(userID int64) ([]Tag, error) {
	rows, err := s.db.Query(`SELECT t.id, t.name, t.color, (SELECT COUNT(*) FROM file_tags f WHERE f.tag_id=t.id AND f.path LIKE '/%')
		FROM tags t WHERE t.user_id=? ORDER BY t.name COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Create(userID int64, name, color string) (Tag, error) {
	name, err := check(name, color)
	if err != nil {
		return Tag{}, err
	}
	res, err := s.db.Exec(`INSERT INTO tags(user_id,name,color) VALUES(?,?,?)`, userID, name, color)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Tag{}, ErrExists
		}
		return Tag{}, err
	}
	id, _ := res.LastInsertId()
	return Tag{ID: id, Name: name, Color: color}, nil
}

func (s *Store) Update(userID, id int64, name, color string) error {
	name, err := check(name, color)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE tags SET name=?, color=? WHERE id=? AND user_id=?`, name, color, id, userID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrExists
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Delete(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM tags WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) owned(userID, id int64) bool {
	var one int
	return s.db.QueryRow(`SELECT 1 FROM tags WHERE id=? AND user_id=?`, id, userID).Scan(&one) == nil
}

// Set adds (on) or removes the tag on the paths.
func (s *Store) Set(userID, id int64, paths []string, on bool) error {
	if !s.owned(userID, id) {
		return ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range paths {
		if on {
			_, err = tx.Exec(`INSERT OR IGNORE INTO file_tags(tag_id,user_id,path) VALUES(?,?,?)`, id, userID, p)
		} else {
			_, err = tx.Exec(`DELETE FROM file_tags WHERE tag_id=? AND path=?`, id, p)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Paths lists the items carrying the tag.
func (s *Store) Paths(userID, id int64) ([]string, error) {
	if !s.owned(userID, id) {
		return nil, ErrNotFound
	}
	rows, err := s.db.Query(`SELECT path FROM file_tags WHERE tag_id=? AND path LIKE '/%' ORDER BY path`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// Children returns the tag ids on the direct children of dir, by name.
func (s *Store) Children(userID int64, dir string) map[string][]int64 {
	out := map[string][]int64{}
	rows, err := s.db.Query(`SELECT path, tag_id FROM file_tags WHERE user_id=? AND path LIKE ? ESCAPE '\' ORDER BY tag_id`, userID, likePrefix(dir))
	if err != nil {
		return out
	}
	defer rows.Close()
	base := strings.TrimSuffix(dir, "/") + "/"
	for rows.Next() {
		var p string
		var id int64
		if rows.Scan(&p, &id) == nil {
			if name := strings.TrimPrefix(p, base); !strings.Contains(name, "/") {
				out[name] = append(out[name], id)
			}
		}
	}
	return out
}

// Of returns the tag ids on each of the paths.
func (s *Store) Of(userID int64, paths []string) map[string][]int64 {
	out := map[string][]int64{}
	for _, p := range paths {
		rows, err := s.db.Query(`SELECT tag_id FROM file_tags WHERE user_id=? AND path=? ORDER BY tag_id`, userID, p)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				out[p] = append(out[p], id)
			}
		}
		rows.Close()
	}
	return out
}

// Move re-keys the tags of from and everything below it to to.
func (s *Store) Move(userID int64, from, to string) {
	if from == to || from == "/" {
		return
	}
	s.db.Exec(`UPDATE OR REPLACE file_tags SET path = ? || substr(path, length(?)+1)
		WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
}

// Gone drops the tags of an item deleted for good (and everything below it).
func (s *Store) Gone(userID int64, p string) {
	s.db.Exec(`DELETE FROM file_tags WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, userID, p, likePrefix(p))
}
