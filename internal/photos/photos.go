package photos

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrNotFound = errors.New("album not found")

type Album struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
	Cover     string `json:"cover"`
	CreatedAt int64  `json:"createdAt"`
	CoverTime int64  `json:"coverTime,omitempty"` // of the cover photo, so a changed one is loaded again
	CoverSize int64  `json:"coverSize,omitempty"`
}

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) Albums(userID int64) ([]Album, error) {
	rows, err := s.db.Query(`SELECT a.id, a.name, a.created_at, a.cover,
		(SELECT COUNT(*) FROM album_items i WHERE i.album_id = a.id AND i.path LIKE '/%'),
		COALESCE((SELECT path FROM album_items i WHERE i.album_id = a.id AND i.path LIKE '/%' ORDER BY added_at DESC LIMIT 1), '')
		FROM albums a WHERE a.user_id = ? ORDER BY a.name COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Album{}
	for rows.Next() {
		var a Album
		var last string
		if err := rows.Scan(&a.ID, &a.Name, &a.CreatedAt, &a.Cover, &a.Count, &last); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(a.Cover, "/") { // none chosen, or it is in the trash
			a.Cover = last
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Create(userID int64, name string) (*Album, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO albums(user_id, name, created_at) VALUES(?,?,?)`, userID, name, now)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Album{ID: id, Name: name, CreatedAt: now}, nil
}

func (s *Store) owns(userID, id int64) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM albums WHERE id=? AND user_id=?`, id, userID).Scan(&n)
	return n == 1
}

// Update changes the name (unless empty) and the cover (unless nil).
func (s *Store) Update(userID, id int64, name string, cover *string) error {
	res, err := s.db.Exec(`UPDATE albums SET name=COALESCE(NULLIF(?, ''), name), cover=COALESCE(?, cover) WHERE id=? AND user_id=?`, name, cover, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Delete(userID, id int64) error {
	res, err := s.db.Exec(`DELETE FROM albums WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Items lists an album's photo paths, oldest added first.
func (s *Store) Items(userID, id int64) (string, []string, error) {
	var name string
	if err := s.db.QueryRow(`SELECT name FROM albums WHERE id=? AND user_id=?`, id, userID).Scan(&name); err != nil {
		return "", nil, ErrNotFound
	}
	rows, err := s.db.Query(`SELECT path FROM album_items WHERE album_id=? AND path LIKE '/%' ORDER BY added_at, path`, id)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return "", nil, err
		}
		out = append(out, p)
	}
	return name, out, rows.Err()
}

// Add puts photos in an album (or takes them out).
func (s *Store) Add(userID, id int64, paths []string, remove bool) (int, error) {
	if !s.owns(userID, id) {
		return 0, ErrNotFound
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	now := time.Now().UnixNano()
	for i, p := range paths {
		var res sql.Result
		if remove {
			res, err = tx.Exec(`DELETE FROM album_items WHERE album_id=? AND path=?`, id, p)
		} else {
			res, err = tx.Exec(`INSERT OR IGNORE INTO album_items(album_id, path, added_at) VALUES(?,?,?)`, id, p, now+int64(i))
		}
		if err != nil {
			return 0, err
		}
		k, _ := res.RowsAffected()
		n += int(k)
	}
	return n, tx.Commit()
}

func likePrefix(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.TrimSuffix(p, "/")) + `/%`
}

// Move keeps album entries (and known places) when photos or their folders
// are moved or renamed.
func (s *Store) Move(userID int64, from, to string) {
	if from == to || from == "/" {
		return
	}
	s.db.Exec(`UPDATE OR REPLACE album_items SET path = ? || substr(path, length(?)+1)
		WHERE album_id IN (SELECT id FROM albums WHERE user_id=?) AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
	s.db.Exec(`UPDATE albums SET cover = ? || substr(cover, length(?)+1)
		WHERE user_id=? AND (cover=? OR cover LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
	s.db.Exec(`UPDATE OR REPLACE photo_places SET path = ? || substr(path, length(?)+1)
		WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
}

// Gone forgets photos that were deleted for good.
func (s *Store) Gone(userID int64, p string) {
	if p == "/" || p == "" {
		return
	}
	s.db.Exec(`DELETE FROM album_items WHERE album_id IN (SELECT id FROM albums WHERE user_id=?) AND (path=? OR path LIKE ? ESCAPE '\')`, userID, p, likePrefix(p))
	s.db.Exec(`UPDATE albums SET cover='' WHERE user_id=? AND (cover=? OR cover LIKE ? ESCAPE '\')`, userID, p, likePrefix(p))
	s.db.Exec(`DELETE FROM photo_places WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, userID, p, likePrefix(p))
}

// ---- places ----

// CachedPlace returns the stored place of a photo if its size and time match.
func (s *Store) CachedPlace(userID int64, path string, size, mtime int64) (Place, bool) {
	var p Place
	var sz, mt int64
	err := s.db.QueryRow(`SELECT size, mtime, lat, lon, taken, has_gps FROM photo_places WHERE user_id=? AND path=?`, userID, path).
		Scan(&sz, &mt, &p.Lat, &p.Lon, &p.Taken, &p.HasGPS)
	return p, err == nil && sz == size && mt == mtime
}

func (s *Store) SavePlace(userID int64, path string, size, mtime int64, p Place) {
	s.db.Exec(`INSERT INTO photo_places(user_id, path, size, mtime, lat, lon, taken, has_gps) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id, path) DO UPDATE SET size=excluded.size, mtime=excluded.mtime, lat=excluded.lat, lon=excluded.lon,
		taken=excluded.taken, has_gps=excluded.has_gps`, userID, path, size, mtime, p.Lat, p.Lon, p.Taken, p.HasGPS)
}
