package backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/reapertakumi/aerovault/internal/db"
)

func TestSnapshotIncrementalAndPrune(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "aerovault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	files := filepath.Join(dir, "files")
	os.MkdirAll(filepath.Join(files, "1", "docs"), 0o750)
	os.WriteFile(filepath.Join(files, "1", "docs", "a.txt"), []byte("aaa"), 0o640)
	os.WriteFile(filepath.Join(files, "1", "b.txt"), []byte("bbbb"), 0o640)

	m := &Manager{DB: d, FilesDir: files, BackupDir: filepath.Join(dir, "backups"), Keep: 2}
	ctx := context.Background()

	first, err := m.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.BackupDir, first, "aerovault.db")); err != nil {
		t.Fatal("db snapshot missing")
	}

	// change one file, then snapshot again (names have 1s resolution)
	time.Sleep(1100 * time.Millisecond)
	os.WriteFile(filepath.Join(files, "1", "b.txt"), []byte("changed!"), 0o640)
	second, err := m.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a1 := filepath.Join(m.BackupDir, first, "files", "1", "docs", "a.txt")
	a2 := filepath.Join(m.BackupDir, second, "files", "1", "docs", "a.txt")
	if !sameInode(t, a1, a2) {
		t.Fatal("unchanged file was not hard-linked")
	}
	if b, _ := os.ReadFile(filepath.Join(m.BackupDir, second, "files", "1", "b.txt")); string(b) != "changed!" {
		t.Fatalf("changed file content = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(m.BackupDir, first, "files", "1", "b.txt")); string(b) != "bbbb" {
		t.Fatal("old snapshot was modified")
	}

	time.Sleep(1100 * time.Millisecond)
	if _, err := m.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n := m.names(); len(n) != 2 || n[0] != second {
		t.Fatalf("prune kept %v", n)
	}
	if b, _ := os.ReadFile(filepath.Join(m.BackupDir, second, "files", "1", "docs", "a.txt")); string(b) != "aaa" {
		t.Fatal("pruning broke a newer snapshot")
	}

	list, err := m.List()
	if err != nil || len(list) != 3 || list[2].OnDisk {
		t.Fatalf("list: %+v %v", list, err)
	}

	var buf bytes.Buffer
	if err := m.Export(&buf, second); err != nil {
		t.Fatal(err)
	}
	zr, err := zstd.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if _, err := zr.Read(make([]byte, 512)); err != nil {
		t.Fatalf("export not readable: %v", err)
	}
	if err := m.Export(&buf, "../etc"); err != ErrBadName {
		t.Fatal("bad snapshot name accepted")
	}
}

func sameInode(t *testing.T, a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return os.SameFile(fa, fb)
}

func TestPruneRemovesPartial(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{BackupDir: dir, Keep: 7}
	stale := filepath.Join(dir, ".2026-01-01_00-00-00.partial")
	other := filepath.Join(dir, ".keepme")
	os.MkdirAll(filepath.Join(stale, "files"), 0o750)
	os.MkdirAll(other, 0o750)
	m.prune()
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("unfinished snapshot was not removed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unrelated folder was removed")
	}
}
