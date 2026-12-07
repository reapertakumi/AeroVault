package backup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/reapertakumi/aerovault/internal/db"
)

// Check is the result of a restore check on one snapshot.
//
// A backup that was never restored is not known to work, so after each
// backup AeroVault does a test restore: it copies the snapshot's database
// aside and opens it exactly as a restore would (migrations included), runs
// SQLite's integrity check, and reads files back from the snapshot. Files
// that are unchanged in the live tree are compared with it byte for byte.
type Check struct {
	Snapshot string   `json:"snapshot"`
	Full     bool     `json:"full"`
	At       int64    `json:"at"`
	Seconds  float64  `json:"seconds"`
	OK       bool     `json:"ok"`
	DB       string   `json:"db"` // "ok" or what went wrong
	Users    int      `json:"users"`
	Files    int64    `json:"files"`    // regular files in the snapshot
	Read     int64    `json:"read"`     // files read back completely
	Bytes    int64    `json:"bytes"`    // bytes read from the snapshot
	Compared int64    `json:"compared"` // files also compared with the live copy
	Problems []string `json:"problems,omitempty"`
}

const (
	quickBytes = 2 << 30 // a quick check reads at most this much from the snapshot
	quickFiles = 3000
	maxProblem = 20
)

func (c *Check) problem(format string, a ...any) {
	if len(c.Problems) < maxProblem {
		c.Problems = append(c.Problems, fmt.Sprintf(format, a...))
	} else if len(c.Problems) == maxProblem {
		c.Problems = append(c.Problems, "… more problems not listed")
	}
}

// CheckNow runs a restore check on snapshot name. full reads every file;
// otherwise the files new in this snapshot plus a random sample are read
// (about 2 GB at most). It returns ErrBusy while a backup or check runs.
func (m *Manager) CheckNow(ctx context.Context, name string, full bool) (*Check, error) {
	if !m.begin("checking") {
		return nil, ErrBusy
	}
	defer m.end()
	return m.check(ctx, name, full)
}

// StartCheck claims the busy flag and runs CheckNow in the background.
func (m *Manager) StartCheck(name string, full bool) error {
	if !nameRe.MatchString(name) {
		return ErrBadName
	}
	if _, err := os.Stat(filepath.Join(m.BackupDir, name)); err != nil {
		return fs.ErrNotExist
	}
	if !m.begin("checking") {
		return ErrBusy
	}
	go func() {
		defer m.end()
		if _, err := m.check(context.Background(), name, full); err != nil {
			log.Printf("restore check %s: %v", name, err)
		}
	}()
	return nil
}

func (m *Manager) check(ctx context.Context, name string, full bool) (*Check, error) {
	if !nameRe.MatchString(name) {
		return nil, ErrBadName
	}
	root := filepath.Join(m.BackupDir, name)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return nil, fs.ErrNotExist
	}
	start := time.Now()
	c := &Check{Snapshot: name, Full: full, At: start.Unix()}

	uids := m.checkDB(c, root)
	m.checkFiles(ctx, c, root, name, full, uids)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	c.Seconds = time.Since(start).Seconds()
	c.OK = c.DB == "ok" && len(c.Problems) == 0
	m.saveCheck(c)
	if c.OK {
		log.Printf("restore check %s ok: %d of %d files read (%d bytes), %d compared, %.1fs", name, c.Read, c.Files, c.Bytes, c.Compared, c.Seconds)
	} else {
		log.Printf("restore check %s FAILED: db=%s %s", name, c.DB, strings.Join(c.Problems, "; "))
	}
	return c, nil
}

// checkDB restores the database copy into a scratch folder and opens it the
// way AeroVault would after a restore. It returns the user IDs it holds.
func (m *Manager) checkDB(c *Check, root string) []int64 {
	src := filepath.Join(root, "aerovault.db")
	fi, err := os.Stat(src)
	if err != nil {
		c.DB = "database copy missing"
		return nil
	}
	tmp, err := os.MkdirTemp(m.BackupDir, ".restore-test-")
	if err != nil {
		c.DB = "cannot make a scratch folder: " + err.Error()
		return nil
	}
	defer os.RemoveAll(tmp)
	dst := filepath.Join(tmp, "aerovault.db")
	if _, err := copyFile(src, dst, fi); err != nil {
		c.DB = "cannot read the database copy: " + err.Error()
		return nil
	}
	d, err := db.Open(dst)
	if err != nil {
		c.DB = "the restored database does not open: " + err.Error()
		return nil
	}
	defer d.Close()
	var res string
	if err := d.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		if err != nil {
			res = err.Error()
		}
		c.DB = "integrity check failed: " + res
		return nil
	}
	if rows, err := d.Query(`PRAGMA foreign_key_check`); err == nil {
		bad := rows.Next()
		rows.Close()
		if bad {
			c.DB = "broken links between tables"
			return nil
		}
	}
	rows, err := d.Query(`SELECT id FROM users`)
	if err != nil {
		c.DB = "cannot read users: " + err.Error()
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	c.Users = len(ids)
	if c.Users == 0 {
		c.DB = "the database has no accounts"
		return nil
	}
	c.DB = "ok"
	return ids
}

type candidate struct {
	rel  string
	size int64
}

func (m *Manager) checkFiles(ctx context.Context, c *Check, root, name string, full bool, uids []int64) {
	files := filepath.Join(root, "files")
	if fi, err := os.Stat(files); err != nil || !fi.IsDir() {
		c.problem("the files folder is missing")
		return
	}
	// Every account that has files now should have a folder in the snapshot.
	for _, id := range uids {
		dir := strconv.FormatInt(id, 10)
		if ents, err := os.ReadDir(filepath.Join(m.FilesDir, dir)); err == nil && len(ents) > 0 {
			if _, err := os.Stat(filepath.Join(files, dir)); err != nil {
				c.problem("files of account %s are missing", dir)
			}
		}
	}

	prev := m.before(name)
	var fresh, sample []candidate // fresh: copied in this snapshot
	seen := 0
	err := filepath.WalkDir(files, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			c.problem("cannot list %s: %v", relOf(files, p), err)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			c.problem("cannot read %s: %v", relOf(files, p), err)
			return nil
		}
		c.Files++
		cand := candidate{relOf(files, p), fi.Size()}
		if full {
			fresh = append(fresh, cand)
			return nil
		}
		isNew := true
		if prev != "" {
			if pfi, err := os.Stat(filepath.Join(m.BackupDir, prev, "files", cand.rel)); err == nil && os.SameFile(fi, pfi) {
				isNew = false
			}
		}
		if isNew && len(fresh) < quickFiles {
			fresh = append(fresh, cand)
			return nil
		}
		// reservoir sample of the rest
		seen++
		if len(sample) < quickFiles {
			sample = append(sample, cand)
		} else if j := rand.IntN(seen); j < quickFiles {
			sample[j] = cand
		}
		return nil
	})
	if err != nil {
		return
	}
	rand.Shuffle(len(sample), func(i, j int) { sample[i], sample[j] = sample[j], sample[i] })

	buf := make([]byte, 256<<10)
	for _, list := range [][]candidate{fresh, sample} {
		for _, f := range list {
			if ctx.Err() != nil {
				return
			}
			if !full && c.Read > 0 {
				if c.Read >= quickFiles {
					return
				}
				if c.Bytes+f.size > quickBytes {
					continue // too big for what is left of the budget; try smaller ones
				}
			}
			m.readBack(c, files, f, buf)
		}
	}
}

// readBack reads one file from the snapshot to the end and, if the live
// file looks unchanged (same size and time), compares their contents.
func (m *Manager) readBack(c *Check, files string, f candidate, buf []byte) {
	snap := filepath.Join(files, filepath.FromSlash(f.rel))
	sum, n, err := hashFile(snap, buf)
	if err != nil {
		c.problem("%s cannot be read back: %v", f.rel, err)
		return
	}
	c.Read++
	c.Bytes += n
	if n != f.size {
		c.problem("%s is shorter than it should be", f.rel)
		return
	}
	live := filepath.Join(m.FilesDir, filepath.FromSlash(f.rel))
	lfi, err := os.Stat(live)
	sfi, serr := os.Stat(snap)
	if err != nil || serr != nil || lfi.Size() != sfi.Size() || absDur(lfi.ModTime().Sub(sfi.ModTime())) >= 2*time.Second {
		return // changed or deleted since: nothing to compare with
	}
	lsum, _, err := hashFile(live, buf)
	if err != nil {
		return
	}
	c.Compared++
	if lsum != sum {
		c.problem("%s in the backup differs from your file although both have the same size and date", f.rel)
	}
}

func hashFile(p string, buf []byte) ([32]byte, int64, error) {
	var sum [32]byte
	f, err := os.Open(p)
	if err != nil {
		return sum, 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.CopyBuffer(h, struct{ io.Reader }{f}, buf)
	if err != nil {
		return sum, n, err
	}
	copy(sum[:], h.Sum(nil))
	return sum, n, nil
}

func relOf(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}

// before returns the snapshot taken just before name, or "".
func (m *Manager) before(name string) string {
	prev := ""
	for _, n := range m.names() {
		if n >= name {
			break
		}
		prev = n
	}
	return prev
}

func (m *Manager) saveCheck(c *Check) {
	b, _ := json.Marshal(c)
	var n int64
	res, err := m.DB.Exec(`UPDATE backups SET check_json=? WHERE name=?`, string(b), c.Snapshot)
	if err == nil {
		n, _ = res.RowsAffected()
	}
	if n == 0 {
		// a snapshot the database does not know (e.g. copied back after a restore)
		m.mu.Lock()
		if m.checks == nil {
			m.checks = map[string]*Check{}
		}
		m.checks[c.Snapshot] = c
		m.mu.Unlock()
	}
}

func parseCheck(s string) *Check {
	if s == "" {
		return nil
	}
	var c Check
	if json.Unmarshal([]byte(s), &c) != nil {
		return nil
	}
	return &c
}
