package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListCountsItems(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, _ := s.UserRoot(1)
	dir := filepath.Join(root, "Holiday")
	os.MkdirAll(filepath.Join(dir, "sub"), 0o750)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o640)
	count := func() int {
		t.Helper()
		l, err := s.List(root, "/")
		if err != nil || len(l) != 1 || l[0].Items == nil {
			t.Fatalf("list: %+v %v", l, err)
		}
		return *l[0].Items
	}
	if n := count(); n != 2 {
		t.Fatalf("items = %d, want 2", n)
	}
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o640)
	os.Chtimes(dir, time.Now(), time.Now().Add(time.Second)) // coarse clocks
	if n := count(); n != 3 {
		t.Fatalf("after adding a file: items = %d, want 3", n)
	}
}
