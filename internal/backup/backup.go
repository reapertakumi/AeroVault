// Package backup makes consistent, incremental snapshots of AeroVault.
//
// Each snapshot is a directory BackupDir/<timestamp>/ holding:
//   - aerovault.db : a consistent copy of the SQLite database (VACUUM INTO)
//   - files/       : the full file tree. Files unchanged since the previous
//     snapshot are hard links to it, so they cost no extra space or time.
//
// Every snapshot is therefore a complete, browsable copy that can be restored
// by copying it back, and deleting old snapshots never breaks newer ones.
package backup

import (
	"archive/tar"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

const nameLayout = "2006-01-02_15-04-05"

var (
	ErrBusy    = errors.New("a backup is already running")
	ErrBadName = errors.New("invalid snapshot name")
	nameRe     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}$`)
)

type Manager struct {
	DB        *sql.DB
	FilesDir  string // live files tree
	BackupDir string
	Keep      int
	// AfterRun, if set, is called with each new snapshot's directory once it
	// is written and checked (the off-site copy hooks in here).
	AfterRun func(ctx context.Context, dir string)

	mu      sync.Mutex
	running bool
	phase   string            // "backing up" or "checking" while running
	checks  map[string]*Check // checks of snapshots the database does not know
}

type Snapshot struct {
	Name       string `json:"name"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
	Status     string `json:"status"`
	Files      int64  `json:"files"`
	Copied     int64  `json:"copied"`
	Linked     int64  `json:"linked"`
	Bytes      int64  `json:"bytes"` // bytes newly copied
	Error      string `json:"error,omitempty"`
	OnDisk     bool   `json:"onDisk"`
	Check      *Check `json:"check,omitempty"`
}

type stats struct{ files, copied, linked, bytes int64 }

func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// Phase says what is running: "backing up", "checking" or "".
func (m *Manager) Phase() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.phase
}

func (m *Manager) begin(phase string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return false
	}
	m.running, m.phase = true, phase
	return true
}

func (m *Manager) end() {
	m.mu.Lock()
	m.running, m.phase = false, ""
	m.mu.Unlock()
	debug.FreeOSMemory() // a backup walks every file; give that memory back
}

// Interrupted marks backups that a crash or restart cut off as failed. Call it
// when the server starts.
func (m *Manager) Interrupted() {
	m.DB.Exec(`UPDATE backups SET status='failed', finished_at=?, error='AeroVault stopped during this backup' WHERE status='running'`, time.Now().Unix())
}

// Run takes a snapshot now. It returns ErrBusy if one is already in progress.
func (m *Manager) Run(ctx context.Context) (string, error) {
	if !m.begin("backing up") {
		return "", ErrBusy
	}
	defer m.end()

	if err := os.MkdirAll(m.BackupDir, 0o750); err != nil {
		return "", err
	}
	start := time.Now()
	name := start.Format(nameLayout)
	res, err := m.DB.Exec(`INSERT INTO backups(name,started_at,status) VALUES(?,?,'running')`, name, start.Unix())
	if err != nil {
		return "", err
	}
	rowID, _ := res.LastInsertId()

	st, err := m.snapshot(ctx, name)
	status, errText := "ok", ""
	if err != nil {
		status, errText = "failed", err.Error()
	}
	m.DB.Exec(`UPDATE backups SET finished_at=?,status=?,files=?,copied=?,linked=?,bytes=?,error=? WHERE id=?`,
		time.Now().Unix(), status, st.files, st.copied, st.linked, st.bytes, errText, rowID)
	if err != nil {
		log.Printf("backup %s failed: %v", name, err)
		return name, err
	}
	log.Printf("backup %s ok: %d files (%d copied, %d linked, %d bytes) in %s",
		name, st.files, st.copied, st.linked, st.bytes, time.Since(start).Round(time.Millisecond))
	m.prune()
	// Test-restore what was just written.
	m.mu.Lock()
	m.phase = "checking"
	m.mu.Unlock()
	if _, err := m.check(ctx, name, false); err != nil {
		log.Printf("restore check %s: %v", name, err)
	}
	if m.AfterRun != nil {
		go m.AfterRun(context.WithoutCancel(ctx), filepath.Join(m.BackupDir, name))
	}
	return name, nil
}

func (m *Manager) snapshot(ctx context.Context, name string) (stats, error) {
	var st stats
	prev := m.latest()
	partial := filepath.Join(m.BackupDir, "."+name+".partial")
	os.RemoveAll(partial)
	if err := os.MkdirAll(filepath.Join(partial, "files"), 0o750); err != nil {
		return st, err
	}
	fail := func(err error) (stats, error) { os.RemoveAll(partial); return st, err }

	// 1. Consistent database copy while the app keeps running.
	dbOut := filepath.Join(partial, "aerovault.db")
	if _, err := m.DB.ExecContext(ctx, `VACUUM INTO ?`, dbOut); err != nil {
		return fail(fmt.Errorf("database snapshot: %w", err))
	}

	// 2. Incremental file tree.
	var prevFiles string
	if prev != "" {
		prevFiles = filepath.Join(m.BackupDir, prev, "files")
	}
	dstRoot := filepath.Join(partial, "files")
	err := filepath.WalkDir(m.FilesDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // deleted while walking
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(m.FilesDir, p)
		dst := filepath.Join(dstRoot, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(dst, 0o750)
		case !d.Type().IsRegular():
			return nil // skip symlinks, sockets, ...
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		st.files++
		if prevFiles != "" {
			pp := filepath.Join(prevFiles, rel)
			if pfi, err := os.Stat(pp); err == nil && pfi.Mode().IsRegular() &&
				pfi.Size() == fi.Size() && absDur(pfi.ModTime().Sub(fi.ModTime())) < 2*time.Second {
				if os.Link(pp, dst) == nil {
					st.linked++
					return nil
				}
				// filesystem without hard links (e.g. exFAT): fall through to copy
			}
		}
		n, err := copyFile(p, dst, fi)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("copy %s: %w", rel, err)
		}
		st.copied++
		st.bytes += n
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if err := os.Rename(partial, filepath.Join(m.BackupDir, name)); err != nil {
		return fail(err)
	}
	return st, nil
}

func copyFile(src, dst string, fi fs.FileInfo) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return n, err
	}
	os.Chtimes(dst, fi.ModTime(), fi.ModTime())
	return n, nil
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// names returns complete snapshot names, oldest first.
func (m *Manager) names() []string {
	ents, err := os.ReadDir(m.BackupDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && nameRe.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) latest() string {
	n := m.names()
	if len(n) == 0 {
		return ""
	}
	return n[len(n)-1]
}

func (m *Manager) prune() {
	// half-written snapshots left by a crash or power cut
	if ents, err := os.ReadDir(m.BackupDir); err == nil {
		for _, e := range ents {
			if name := e.Name(); e.IsDir() && strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".partial") &&
				nameRe.MatchString(strings.TrimSuffix(strings.TrimPrefix(name, "."), ".partial")) {
				if err := os.RemoveAll(filepath.Join(m.BackupDir, name)); err == nil {
					log.Printf("backup removed unfinished %s", name)
				}
			}
		}
	}
	n := m.names()
	for len(n) > m.Keep {
		if err := os.RemoveAll(filepath.Join(m.BackupDir, n[0])); err != nil {
			log.Printf("backup prune %s: %v", n[0], err)
			return
		}
		log.Printf("backup pruned %s", n[0])
		n = n[1:]
	}
}

// List returns recent backup runs, newest first, marking which are still on disk.
func (m *Manager) List() ([]Snapshot, error) {
	onDisk := map[string]bool{}
	for _, n := range m.names() {
		onDisk[n] = true
	}
	rows, err := m.DB.Query(`SELECT name,started_at,COALESCE(finished_at,0),status,files,copied,linked,bytes,COALESCE(error,''),COALESCE(check_json,'')
		FROM backups ORDER BY id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Snapshot{}
	seen := map[string]bool{}
	for rows.Next() {
		var s Snapshot
		var check string
		if err := rows.Scan(&s.Name, &s.StartedAt, &s.FinishedAt, &s.Status, &s.Files, &s.Copied, &s.Linked, &s.Bytes, &s.Error, &check); err != nil {
			return nil, err
		}
		s.Check = parseCheck(check)
		s.OnDisk = onDisk[s.Name]
		seen[s.Name] = true
		out = append(out, s)
	}
	// Snapshots on disk that the DB doesn't know (e.g. after a restore).
	for n := range onDisk {
		if !seen[n] {
			t, _ := time.ParseInLocation(nameLayout, n, time.Local)
			out = append(out, Snapshot{Name: n, StartedAt: t.Unix(), Status: "ok", OnDisk: true})
		}
	}
	m.mu.Lock()
	for i := range out {
		if c := m.checks[out[i].Name]; c != nil {
			out[i].Check = c
		}
	}
	m.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, rows.Err()
}

// Latest returns the newest complete snapshot name, or "".
func (m *Manager) Latest() string { return m.latest() }

// Dir is the directory of a snapshot.
func (m *Manager) Dir(name string) string { return filepath.Join(m.BackupDir, name) }

// Export streams snapshot name as a .tar.zst archive.
func (m *Manager) Export(w io.Writer, name string) error {
	if !nameRe.MatchString(name) {
		return ErrBadName
	}
	root := filepath.Join(m.BackupDir, name)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return fs.ErrNotExist
	}
	zw, err := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(2))
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zw)
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		hdr, err := tar.FileInfoHeader(fi, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join("aerovault-"+name, rel))
		if fi.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if fi.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		f.Close()
		return err
	})
	if err != nil {
		zw.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// Schedule runs a backup every day at hh:mm local time until ctx is done.
func (m *Manager) Schedule(ctx context.Context, hh, mm int) {
	for {
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, now.Location())
		if !next.After(now) {
			next = next.AddDate(0, 0, 1)
		}
		log.Printf("next scheduled backup: %s", next.Format(time.RFC3339))
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
			if _, err := m.Run(ctx); err != nil && !errors.Is(err, ErrBusy) {
				log.Printf("scheduled backup: %v", err)
			}
		}
	}
}

// ValidName reports whether s looks like a snapshot name.
func ValidName(s string) bool { return nameRe.MatchString(s) && !strings.Contains(s, "..") }
