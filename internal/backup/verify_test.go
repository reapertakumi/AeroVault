package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/db"
)

func setupCheck(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "aerovault.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.Exec(`INSERT INTO users(id,username,password_hash,is_admin,created_at) VALUES(1,'alex','x',1,0)`); err != nil {
		t.Fatal(err)
	}
	files := filepath.Join(dir, "files")
	os.MkdirAll(filepath.Join(files, "1", "docs"), 0o750)
	os.WriteFile(filepath.Join(files, "1", "docs", "a.txt"), []byte("hello world"), 0o640)
	os.WriteFile(filepath.Join(files, "1", "photo.jpg"), make([]byte, 100000), 0o640)
	return &Manager{DB: d, FilesDir: files, BackupDir: filepath.Join(dir, "backups"), Keep: 5}, files
}

func latestCheck(t *testing.T, m *Manager) *Check {
	t.Helper()
	list, err := m.List()
	if err != nil || len(list) == 0 || list[0].Check == nil {
		t.Fatalf("no check recorded: %+v %v", list, err)
	}
	return list[0].Check
}

func TestRestoreCheckAfterBackup(t *testing.T) {
	m, _ := setupCheck(t)
	if _, err := m.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := latestCheck(t, m)
	if !c.OK || c.DB != "ok" || c.Users != 1 || c.Files != 2 || c.Read != 2 || c.Compared != 2 {
		t.Fatalf("check = %+v", c)
	}
}

func TestRestoreCheckFindsDamage(t *testing.T) {
	m, _ := setupCheck(t)
	ctx := context.Background()
	name, err := m.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Flip bytes in the backup copy without changing size or date: only a
	// read-back that compares content can notice.
	p := filepath.Join(m.BackupDir, name, "files", "1", "docs", "a.txt")
	fi, _ := os.Stat(p)
	os.WriteFile(p, []byte("HELLO WORLD"), 0o640)
	os.Chtimes(p, fi.ModTime(), fi.ModTime())

	c, err := m.CheckNow(ctx, name, true)
	if err != nil {
		t.Fatal(err)
	}
	if c.OK || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "docs/a.txt") {
		t.Fatalf("damage not found: %+v", c)
	}
	if latestCheck(t, m).OK {
		t.Fatal("failed check not saved")
	}

	// A damaged database copy.
	os.WriteFile(filepath.Join(m.BackupDir, name, "aerovault.db"), []byte("not a database at all, just junk bytes"), 0o640)
	c, _ = m.CheckNow(ctx, name, false)
	if c.OK || c.DB == "ok" {
		t.Fatalf("broken database passed: %+v", c)
	}

	// A missing account folder.
	os.RemoveAll(filepath.Join(m.BackupDir, name, "files", "1"))
	c, _ = m.CheckNow(ctx, name, false)
	if c.OK {
		t.Fatalf("missing files passed: %+v", c)
	}
}

func TestQuickCheckReadsNewFilesFirst(t *testing.T) {
	m, files := setupCheck(t)
	ctx := context.Background()
	if _, err := m.Run(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	os.WriteFile(filepath.Join(files, "1", "new.txt"), []byte("new"), 0o640)
	name, err := m.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CheckNow(ctx, "../x", false); err != ErrBadName {
		t.Fatal("bad name accepted")
	}
	c := latestCheck(t, m)
	if c.Snapshot != name || !c.OK || c.Files != 3 || c.Read != 3 {
		t.Fatalf("check = %+v", c)
	}
}
