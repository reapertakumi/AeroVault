package files

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Versioning modes, after Syncthing's file versioning.
const (
	ModeOff       = "off"       // replaced files are gone
	ModeTrashcan  = "trashcan"  // keep the last replaced copy of each file
	ModeSimple    = "simple"    // keep the last N copies of each file
	ModeStaggered = "staggered" // keep fewer copies the older they get
)

// Retention is a user's choice of how long old file versions and deleted
// items are kept.
type Retention struct {
	Mode string `json:"mode"`
	// Keep is how many versions of each file Simple keeps.
	Keep int `json:"keep"`
	// Days: Trash can and Simple remove versions older than this, Staggered
	// uses it as the maximum age. 0 means never.
	Days int `json:"days"`
	// TrashDays is how long deleted items stay in the trash. 0 means until
	// the user empties it.
	TrashDays int `json:"trashDays"`
}

// DefaultRetention applies until a user changes it.
var DefaultRetention = Retention{Mode: ModeSimple, Keep: 5, Days: 30, TrashDays: TrashDays}

func (r Retention) Valid() bool {
	switch r.Mode {
	case ModeOff, ModeTrashcan, ModeSimple, ModeStaggered:
	default:
		return false
	}
	return r.Keep >= 1 && r.Keep <= 100 && r.Days >= 0 && r.Days <= 3650 && r.TrashDays >= 0 && r.TrashDays <= 3650
}

// staggered keeps one version per interval, the interval growing with age:
// every 30 s for the first hour, hourly for a day, daily for 30 days, then
// weekly up to the maximum age. These are Syncthing's intervals.
var staggered = []struct{ upTo, every time.Duration }{
	{time.Hour, 30 * time.Second},
	{24 * time.Hour, time.Hour},
	{30 * 24 * time.Hour, 24 * time.Hour},
	{1 << 62, 7 * 24 * time.Hour},
}

// Version is an older copy of a file.
type Version struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	ModTime   int64  `json:"mtime"`     // when that content was last modified
	CreatedAt int64  `json:"createdAt"` // when it was replaced
}

// ErrVersionNotFound means no version with that id belongs to the user.
var ErrVersionNotFound = errors.New("version not found")

// Versions keeps replaced files in DataDir/versions/<user>/<id>. The folder
// is on the same disk as the files, so keeping a version is a hard link or
// a rename, never a copy. Versions count toward the user's storage quota.
type Versions struct {
	db  *sql.DB
	svc *Service
}

func NewVersions(db *sql.DB, svc *Service) *Versions {
	v := &Versions{db: db, svc: svc}
	svc.versions = v
	return v
}

func (v *Versions) userDir(userID int64) string {
	return filepath.Join(v.svc.dataDir, "versions", strconv.FormatInt(userID, 10))
}

// Retention returns the user's settings.
func (v *Versions) Retention(userID int64) Retention {
	r := DefaultRetention
	v.db.QueryRow(`SELECT mode,keep,days,trash_days FROM retention WHERE user_id=?`, userID).
		Scan(&r.Mode, &r.Keep, &r.Days, &r.TrashDays)
	return r
}

// SetRetention saves the user's settings and applies them to existing versions.
func (v *Versions) SetRetention(userID int64, r Retention) error {
	if !r.Valid() {
		return ErrBadPath
	}
	if _, err := v.db.Exec(`INSERT INTO retention(user_id,mode,keep,days,trash_days) VALUES(?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET mode=excluded.mode, keep=excluded.keep, days=excluded.days, trash_days=excluded.trash_days`,
		userID, r.Mode, r.Keep, r.Days, r.TrashDays); err != nil {
		return err
	}
	v.CleanUser(userID, time.Now())
	return nil
}

// junk files that are never worth a version.
func junk(name string) bool {
	return strings.HasPrefix(name, "._") || strings.HasPrefix(name, "~$") || name == ".DS_Store" ||
		strings.EqualFold(name, "Thumbs.db") || strings.EqualFold(name, "desktop.ini") || strings.HasSuffix(name, ".tmp")
}

// Archive keeps the current content of rel as a version, if the user's
// settings want versions. Call it just before the file is replaced. With
// inPlace the file stays where it is (it is hard-linked), for callers that
// then rename a new file over it; otherwise it is moved away, for callers
// that truncate the file and write into it.
func (v *Versions) Archive(userID int64, root, rel string, inPlace bool) error {
	if v.Retention(userID).Mode == ModeOff {
		return nil
	}
	return v.archive(userID, root, rel, inPlace, "")
}

// archive is Archive; the version called spare is not cleaned up.
func (v *Versions) archive(userID int64, root, rel string, inPlace bool, spare string) error {
	clean, err := CleanRel(rel)
	if err != nil {
		return err
	}
	abs, err := Resolve(root, clean)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(abs)
	// Nothing there, a folder, or an empty file (WebDAV clients often write
	// an empty file first): nothing worth keeping.
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || junk(fi.Name()) {
		return nil
	}
	b := make([]byte, 8)
	rand.Read(b)
	ver := Version{ID: hex.EncodeToString(b), Path: clean, Size: fi.Size(), ModTime: fi.ModTime().Unix(), CreatedAt: time.Now().Unix()}
	dir := v.userDir(userID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	dst := filepath.Join(dir, ver.ID)
	if inPlace {
		if err := os.Link(abs, dst); err != nil { // e.g. a filesystem without hard links
			if err := copyFile(abs, dst); err != nil {
				return err
			}
		}
	} else if err := os.Rename(abs, dst); err != nil {
		return err
	}
	if _, err := v.db.Exec(`INSERT INTO versions(id,user_id,path,size,mtime,created_at) VALUES(?,?,?,?,?,?)`,
		ver.ID, userID, ver.Path, ver.Size, ver.ModTime, ver.CreatedAt); err != nil {
		if inPlace {
			os.Remove(dst)
		} else {
			os.Rename(dst, abs)
		}
		return err
	}
	v.clean(userID, clean, v.Retention(userID), time.Now(), spare)
	v.svc.InvalidateUsage(userID)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// List returns the versions of one file, newest first.
func (v *Versions) List(userID int64, rel string) ([]Version, error) {
	clean, err := CleanRel(rel)
	if err != nil {
		return nil, err
	}
	return v.query(`SELECT id,path,size,mtime,created_at FROM versions WHERE user_id=? AND path=?
		ORDER BY created_at DESC, rowid DESC`, userID, clean)
}

func (v *Versions) query(q string, args ...any) ([]Version, error) {
	rows, err := v.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var x Version
		if err := rows.Scan(&x.ID, &x.Path, &x.Size, &x.ModTime, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Get returns a version and where its content is on disk.
func (v *Versions) Get(userID int64, id string) (Version, string, error) {
	var x Version
	err := v.db.QueryRow(`SELECT id,path,size,mtime,created_at FROM versions WHERE id=? AND user_id=?`, id, userID).
		Scan(&x.ID, &x.Path, &x.Size, &x.ModTime, &x.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return x, "", ErrVersionNotFound
	}
	return x, filepath.Join(v.userDir(userID), x.ID), err
}

// Restore puts a version back in place of the file. The current content is
// kept as a version first (whatever the settings), so a restore can itself
// be undone.
func (v *Versions) Restore(userID int64, root, id string) (string, error) {
	ver, src, err := v.Get(userID, id)
	if err != nil {
		return "", err
	}
	abs, err := Resolve(root, ver.Path)
	if err != nil {
		return "", err
	}
	if fi, err := os.Lstat(abs); err == nil && fi.IsDir() {
		return "", ErrExists
	}
	if err := v.archive(userID, root, ver.Path, true, id); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
		return "", err
	}
	if err := os.Rename(src, abs); err != nil {
		return "", err
	}
	mt := time.Unix(ver.ModTime, 0)
	os.Chtimes(abs, mt, mt)
	v.db.Exec(`DELETE FROM versions WHERE id=?`, id)
	v.svc.InvalidateUsage(userID)
	return ver.Path, nil
}

// Delete removes one version.
func (v *Versions) Delete(userID int64, id string) error {
	if _, _, err := v.Get(userID, id); err != nil {
		return err
	}
	v.remove(userID, id)
	v.svc.InvalidateUsage(userID)
	return nil
}

func (v *Versions) remove(userID int64, id string) {
	if err := os.Remove(filepath.Join(v.userDir(userID), id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("versions: remove %s: %v", id, err)
		return
	}
	v.db.Exec(`DELETE FROM versions WHERE id=?`, id)
}

// DeleteAll removes every version a user has and returns how many.
func (v *Versions) DeleteAll(userID int64) (int, error) {
	var n int
	v.db.QueryRow(`SELECT COUNT(*) FROM versions WHERE user_id=?`, userID).Scan(&n)
	if _, err := v.db.Exec(`DELETE FROM versions WHERE user_id=?`, userID); err != nil {
		return 0, err
	}
	os.RemoveAll(v.userDir(userID))
	v.svc.InvalidateUsage(userID)
	return n, nil
}

// Stats returns how many versions a user has and their total size.
func (v *Versions) Stats(userID int64) (count int, bytes int64) {
	var b sql.NullInt64
	v.db.QueryRow(`SELECT COUNT(*), SUM(size) FROM versions WHERE user_id=?`, userID).Scan(&count, &b)
	return count, b.Int64
}

func (v *Versions) Bytes(userID int64) int64 {
	_, b := v.Stats(userID)
	return b
}

// Counts returns how many versions each file in dir has, by name.
func (v *Versions) Counts(userID int64, dir string) map[string]int {
	out := map[string]int{}
	clean, err := CleanRel(dir)
	if err != nil {
		return out
	}
	prefix := strings.TrimSuffix(clean, "/") + "/"
	q, args := `SELECT path, COUNT(*) FROM versions WHERE user_id=? AND path LIKE ? ESCAPE '\' GROUP BY path`,
		[]any{userID, likePrefix(strings.TrimSuffix(clean, "/"))}
	if clean == "/" {
		q, args = `SELECT path, COUNT(*) FROM versions WHERE user_id=? GROUP BY path`, []any{userID}
	}
	rows, err := v.db.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var n int
		if rows.Scan(&p, &n) == nil {
			if rest := strings.TrimPrefix(p, prefix); rest != p && !strings.Contains(rest, "/") {
				out[rest] = n
			}
		}
	}
	return out
}

// Move keeps the versions of a file, or of everything in a folder, with it
// when it is moved or renamed.
func (v *Versions) Move(userID int64, from, to string) error {
	from, err := CleanRel(from)
	if err != nil {
		return err
	}
	to, err = CleanRel(to)
	if err != nil {
		return err
	}
	_, err = v.db.Exec(`UPDATE versions SET path = ? || substr(path, length(?)+1)
		WHERE user_id=? AND (path=? OR path LIKE ? ESCAPE '\')`, to, from, userID, from, likePrefix(from))
	return err
}

// clean applies the user's settings to the versions of one file. The one
// called spare (about to be restored) stays and does not count.
func (v *Versions) clean(userID int64, p string, r Retention, now time.Time, spare string) {
	list, err := v.query(`SELECT id,path,size,mtime,created_at FROM versions WHERE user_id=? AND path=? AND id<>?
		ORDER BY created_at DESC, rowid DESC`, userID, p, spare)
	if err != nil {
		return
	}
	for _, id := range expired(list, r, now) {
		v.remove(userID, id)
	}
}

// expired picks the versions (newest first) that the settings no longer keep.
func expired(list []Version, r Retention, now time.Time) []string {
	var out []string
	maxAge := time.Duration(r.Days) * 24 * time.Hour
	tooOld := func(x Version) bool { return r.Days > 0 && now.Sub(time.Unix(x.CreatedAt, 0)) > maxAge }
	switch r.Mode {
	case ModeOff: // keep what is there; the user can delete it under Storage
	case ModeTrashcan, ModeSimple:
		keep := r.Keep
		if r.Mode == ModeTrashcan {
			keep = 1
		}
		for i, x := range list {
			if i >= keep || tooOld(x) {
				out = append(out, x.ID)
			}
		}
	case ModeStaggered:
		var last *Version
		for i := range list {
			x := &list[i]
			if tooOld(*x) {
				out = append(out, x.ID)
				continue
			}
			if last == nil {
				last = x
				continue
			}
			age := now.Sub(time.Unix(x.CreatedAt, 0))
			every := staggered[len(staggered)-1].every
			for _, s := range staggered {
				if age < s.upTo {
					every = s.every
					break
				}
			}
			if time.Duration(last.CreatedAt-x.CreatedAt)*time.Second < every {
				out = append(out, x.ID)
			} else {
				last = x
			}
		}
	}
	return out
}

// CleanUser applies a user's settings to all their versions.
func (v *Versions) CleanUser(userID int64, now time.Time) {
	r := v.Retention(userID)
	rows, err := v.db.Query(`SELECT DISTINCT path FROM versions WHERE user_id=?`, userID)
	if err != nil {
		return
	}
	var paths []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			paths = append(paths, p)
		}
	}
	rows.Close()
	for _, p := range paths {
		v.clean(userID, p, r, now, "")
	}
	v.svc.InvalidateUsage(userID)
}

// CleanAll applies everyone's settings; run it now and then so versions age out.
func (v *Versions) CleanAll(now time.Time) {
	rows, err := v.db.Query(`SELECT DISTINCT user_id FROM versions`)
	if err != nil {
		return
	}
	var users []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			users = append(users, id)
		}
	}
	rows.Close()
	for _, id := range users {
		v.CleanUser(id, now)
	}
}

// DeleteUser removes a user's versions folder (the rows go with the user).
func (v *Versions) DeleteUser(userID int64) error {
	return os.RemoveAll(v.userDir(userID))
}

// name of a version's file, for downloads: "report (2026-12-07 0812).pdf".
func VersionName(x Version) string {
	name := path.Base(x.Path)
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	return strings.TrimSuffix(name, ext) + " (" + time.Unix(x.ModTime, 0).Format("2006-01-02 1504") + ")" + ext
}
