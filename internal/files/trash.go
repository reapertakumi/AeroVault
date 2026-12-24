package files

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TrashDays is how long deleted items are kept by default before they are
// removed for good (each user can change it).
const TrashDays = 30

// ErrTrashNotFound means no trash item with that id belongs to the user.
var ErrTrashNotFound = errors.New("not in the trash")

// TrashItem is one deleted file or folder.
type TrashItem struct {
	ID        string `json:"id"`
	OrigPath  string `json:"origPath"`
	Name      string `json:"name"`
	IsDir     bool   `json:"isDir"`
	Size      int64  `json:"size"`
	DeletedAt int64  `json:"deletedAt"`
}

// Trash moves deleted items to DataDir/trash/<user>/<id>/<name>. That is on
// the same disk as the files, so moving even a huge folder is instant, and
// restoring is a rename back. Items count toward the user's storage quota.
type Trash struct {
	db     *sql.DB
	svc    *Service
	styles *Styles

	// Follow and Drop, when set, let other per-path data (tags) go to the
	// trash, come back and be deleted with an item, like folder styles.
	Follow func(userID int64, from, to string)
	Drop   func(userID int64, key string)
}

func NewTrash(db *sql.DB, svc *Service, styles *Styles) *Trash {
	t := &Trash{db: db, svc: svc, styles: styles}
	svc.trash = t
	return t
}

func (t *Trash) userDir(userID int64) string {
	return filepath.Join(t.svc.dataDir, "trash", strconv.FormatInt(userID, 10))
}
func (t *Trash) itemDir(userID int64, id string) string {
	return filepath.Join(t.userDir(userID), id)
}
func styleKey(id string) string { return ":trash/" + id }

// Bytes is the total size of a user's trash.
func (t *Trash) Bytes(userID int64) int64 {
	var n sql.NullInt64
	t.db.QueryRow(`SELECT SUM(size) FROM trash WHERE user_id=?`, userID).Scan(&n)
	return n.Int64
}

// Move puts the file or folder at rel (inside root) into the trash.
func (t *Trash) Move(userID int64, root, rel string) (*TrashItem, error) {
	clean, err := CleanRel(rel)
	if err != nil {
		return nil, err
	}
	abs, err := Resolve(root, clean)
	if err != nil {
		return nil, err
	}
	if abs == filepath.Clean(root) {
		return nil, ErrBadPath
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	size := fi.Size()
	if fi.IsDir() {
		size = 0
		filepath.WalkDir(abs, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if i, err := d.Info(); err == nil {
					size += i.Size()
				}
			}
			return nil
		})
	}
	b := make([]byte, 8)
	rand.Read(b)
	it := &TrashItem{ID: hex.EncodeToString(b), OrigPath: clean, Name: fi.Name(), IsDir: fi.IsDir(), Size: size, DeletedAt: time.Now().Unix()}
	dir := t.itemDir(userID, it.ID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	if err := os.Rename(abs, filepath.Join(dir, it.Name)); err != nil {
		os.Remove(dir)
		return nil, err
	}
	if _, err := t.db.Exec(`INSERT INTO trash(id,user_id,orig_path,name,is_dir,size,deleted_at) VALUES(?,?,?,?,?,?,?)`,
		it.ID, userID, it.OrigPath, it.Name, it.IsDir, it.Size, it.DeletedAt); err != nil {
		os.Rename(filepath.Join(dir, it.Name), abs) // put it back
		os.Remove(dir)
		return nil, err
	}
	t.styles.Move(userID, clean, styleKey(it.ID)) // colour, icon and star
	if t.Follow != nil {
		t.Follow(userID, clean, styleKey(it.ID))
	}
	t.svc.InvalidateUsage(userID)
	return it, nil
}

func (t *Trash) get(userID int64, id string) (*TrashItem, error) {
	it := &TrashItem{}
	err := t.db.QueryRow(`SELECT id,orig_path,name,is_dir,size,deleted_at FROM trash WHERE id=? AND user_id=?`, id, userID).
		Scan(&it.ID, &it.OrigPath, &it.Name, &it.IsDir, &it.Size, &it.DeletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTrashNotFound
	}
	return it, err
}

// List returns a user's trash, newest first.
func (t *Trash) List(userID int64) ([]TrashItem, error) {
	rows, err := t.db.Query(`SELECT id,orig_path,name,is_dir,size,deleted_at FROM trash WHERE user_id=? ORDER BY deleted_at DESC, rowid DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrashItem{}
	for rows.Next() {
		var it TrashItem
		if err := rows.Scan(&it.ID, &it.OrigPath, &it.Name, &it.IsDir, &it.Size, &it.DeletedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Restore moves an item back to where it was. If something else now has that
// name, it comes back as "name (restored).ext". It returns the new path.
func (t *Trash) Restore(userID int64, root, id string) (string, error) {
	it, err := t.get(userID, id)
	if err != nil {
		return "", err
	}
	src := filepath.Join(t.itemDir(userID, id), it.Name)
	t.svc.placing.Lock()
	defer t.svc.placing.Unlock()
	dest := it.OrigPath
	for i := 1; ; i++ {
		abs, err := Resolve(root, dest)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
				return "", err
			}
			if err := os.Rename(src, abs); err != nil {
				return "", err
			}
			break
		}
		dest = restoredName(it.OrigPath, i)
	}
	t.db.Exec(`DELETE FROM trash WHERE id=?`, id)
	os.Remove(t.itemDir(userID, id))
	t.styles.Move(userID, styleKey(id), dest)
	if t.Follow != nil {
		t.Follow(userID, styleKey(id), dest)
	}
	t.svc.InvalidateUsage(userID)
	return dest, nil
}

func restoredName(p string, i int) string {
	dir, name := path.Split(p)
	ext := path.Ext(name)
	if ext == name { // ".bashrc"
		ext = ""
	}
	suffix := " (restored)"
	if i > 1 {
		suffix = " (restored " + strconv.Itoa(i) + ")"
	}
	return dir + strings.TrimSuffix(name, ext) + suffix + ext
}

// Delete removes one item for good.
func (t *Trash) Delete(userID int64, id string) error {
	if _, err := t.get(userID, id); err != nil {
		return err
	}
	if err := os.RemoveAll(t.itemDir(userID, id)); err != nil {
		return err
	}
	t.db.Exec(`DELETE FROM trash WHERE id=?`, id)
	t.styles.Delete(userID, styleKey(id))
	if t.Drop != nil {
		t.Drop(userID, styleKey(id))
	}
	t.svc.InvalidateUsage(userID)
	return nil
}

// Empty removes everything in a user's trash and returns how many items.
func (t *Trash) Empty(userID int64) (int, error) {
	items, err := t.List(userID)
	if err != nil {
		return 0, err
	}
	n := 0
	var first error
	for _, it := range items { // one that can't be removed does not stop the others
		if err := t.Delete(userID, it.ID); err == nil {
			n++
		} else if first == nil {
			first = err
		}
	}
	return n, first
}

// Purge removes items that have been in the trash longer than their owner's
// setting (Retention.TrashDays, 0 meaning keep them).
func (t *Trash) Purge(now time.Time) {
	rows, err := t.db.Query(`SELECT t.id, t.user_id FROM trash t LEFT JOIN retention r ON r.user_id = t.user_id
		WHERE COALESCE(r.trash_days, ?) > 0 AND t.deleted_at < ? - COALESCE(r.trash_days, ?) * 86400`,
		TrashDays, now.Unix(), TrashDays)
	if err != nil {
		return
	}
	type key struct {
		id  string
		uid int64
	}
	var old []key
	for rows.Next() {
		var k key
		if rows.Scan(&k.id, &k.uid) == nil {
			old = append(old, k)
		}
	}
	rows.Close()
	for _, k := range old {
		if err := t.Delete(k.uid, k.id); err != nil {
			log.Printf("trash: purge %s: %v", k.id, err)
		}
	}
	if len(old) > 0 {
		log.Printf("trash: removed %d old item(s)", len(old))
	}
}

// DeleteUser removes a user's trash folder (the rows go with the user).
func (t *Trash) DeleteUser(userID int64) error {
	return os.RemoveAll(t.userDir(userID))
}
