// Package branding keeps the server's own name, logo and wallpaper, set by
// the admin and shown on the sign-in page, the sidebar and Home.
package branding

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Limits on what can be uploaded.
const (
	MaxName = 40
	MaxLogo = 512 << 10
	MaxWall = 6 << 20
)

var ErrType = errors.New("use a PNG, JPEG, WebP or GIF picture")

// Info is what everyone (also signed out) may see.
type Info struct {
	Name    string `json:"name"`
	Logo    bool   `json:"logo"`
	Wall    bool   `json:"wallpaper"`
	Updated int64  `json:"updated"`
}

type Store struct {
	db *sql.DB
	mu sync.Mutex
	c  *Info // cached
}

func New(db *sql.DB) *Store { return &Store{db: db} }

func (s *Store) ensure() {
	s.db.Exec(`INSERT OR IGNORE INTO branding(id) VALUES(1)`)
}

// Get returns the current name and which pictures are set.
func (s *Store) Get() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c != nil {
		return *s.c
	}
	var in Info
	s.db.QueryRow(`SELECT name, logo IS NOT NULL AND length(logo)>0, wall IS NOT NULL AND length(wall)>0, updated FROM branding WHERE id=1`).
		Scan(&in.Name, &in.Logo, &in.Wall, &in.Updated)
	s.c = &in
	return in
}

func (s *Store) changed() {
	s.mu.Lock()
	s.c = nil
	s.mu.Unlock()
}

// SetName sets the server's name ("" for AeroVault).
func (s *Store) SetName(name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if len([]rune(name)) > MaxName {
		return errors.New("the name can be at most 40 characters")
	}
	s.ensure()
	_, err := s.db.Exec(`UPDATE branding SET name=?, updated=? WHERE id=1`, name, time.Now().Unix())
	s.changed()
	return err
}

// PictureType returns the picture's MIME type, or ErrType for anything else
// (SVG is refused: it can hold scripts).
func PictureType(b []byte) (string, error) {
	t := http.DetectContentType(b)
	switch t {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return t, nil
	}
	return "", ErrType
}

// SetPicture stores the logo ("logo") or wallpaper ("wall"); nil removes it.
func (s *Store) SetPicture(which string, b []byte) error {
	if which != "logo" && which != "wall" {
		return errors.New("unknown picture")
	}
	typ := ""
	if len(b) > 0 {
		var err error
		if typ, err = PictureType(b); err != nil {
			return err
		}
	} else {
		b = nil
	}
	s.ensure()
	_, err := s.db.Exec(`UPDATE branding SET `+which+`=?, `+which+`_type=?, updated=? WHERE id=1`, b, typ, time.Now().Unix())
	s.changed()
	return err
}

// Picture returns the logo or wallpaper and its type; nil when not set.
func (s *Store) Picture(which string) ([]byte, string) {
	if which != "logo" && which != "wall" {
		return nil, ""
	}
	var b []byte
	var typ string
	if s.db.QueryRow(`SELECT `+which+`, `+which+`_type FROM branding WHERE id=1`).Scan(&b, &typ) != nil || len(b) == 0 {
		return nil, ""
	}
	return b, typ
}
