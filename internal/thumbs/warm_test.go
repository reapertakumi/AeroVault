package thumbs

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWarmer(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "files")
	os.MkdirAll(filepath.Join(root, "a", ".hidden"), 0o755)
	writeJPEG(t, filepath.Join(root, "old.jpg"), 800, 600, nil)
	writeJPEG(t, filepath.Join(root, "a", ".hidden", "skip.jpg"), 400, 300, nil)
	s, _ := New(filepath.Join(dir, "cache"), 64<<20)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.RunWarmer(ctx, func() map[int64]string { return map[int64]string{1: root} }, 0)

	writeJPEG(t, filepath.Join(root, "a", "new.jpg"), 800, 600, nil)
	s.Warm(1, "/a/new.jpg", filepath.Join(root, "a", "new.jpg"))
	s.Warm(1, "/notes.txt", filepath.Join(root, "notes.txt")) // ignored

	deadline := time.Now().Add(5 * time.Second)
	for s.Made() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if got := s.Made(); got != 2 {
		t.Fatalf("made %d thumbnails, want 2 (hidden folders skipped)", got)
	}
	for _, rel := range []string{"/old.jpg", "/a/new.jpg"} {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		fi, _ := os.Stat(abs)
		if _, err := os.Stat(s.cachePath(1, rel, fi, Thumb)); err != nil {
			t.Errorf("%s: no cached thumbnail", rel)
		}
	}
}
