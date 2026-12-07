package files

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	ok := map[string]string{
		"":           root,
		"/":          root,
		"a/b":        filepath.Join(root, "a", "b"),
		"/a/../b":    filepath.Join(root, "b"),
		"/../../etc": filepath.Join(root, "etc"), // Clean("/..") stays at root
		"./x/./y":    filepath.Join(root, "x", "y"),
	}
	for in, want := range ok {
		got, err := Resolve(root, in)
		if err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"a\x00b", `..\..\windows`, `a\b`} {
		if _, err := Resolve(root, bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("Resolve(%q) err = %v; want ErrBadPath", bad, err)
		}
	}
}

func TestServiceOps(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, _ := s.UserRoot(1)
	if _, err := s.WriteStream(1, root, "/docs/a.txt", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir(root, "/docs"); !errors.Is(err, ErrExists) {
		t.Fatalf("mkdir existing: %v", err)
	}
	if err := s.Move(root, "/docs", "/docs/sub"); !errors.Is(err, ErrBadPath) {
		t.Fatalf("move into self: %v", err)
	}
	if err := s.Move(root, "/docs/a.txt", "/b.txt"); err != nil {
		t.Fatal(err)
	}
	ents, _ := s.List(root, "/")
	if len(ents) != 2 || !ents[0].IsDir || ents[1].Name != "b.txt" || ents[1].Size != 5 {
		t.Fatalf("list: %+v", ents)
	}
	if u, _ := s.Usage(1); u != 5 {
		t.Fatalf("usage = %d", u)
	}
	if err := s.CheckQuota(1, 8, 4); !errors.Is(err, ErrQuota) {
		t.Fatalf("quota: %v", err)
	}
	if err := s.Delete(1, root, "/"); !errors.Is(err, ErrBadPath) {
		t.Fatalf("delete root: %v", err)
	}
	if err := s.Delete(1, root, "/b.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestChunkedUploadOutOfOrder(t *testing.T) {
	s, _ := New(t.TempDir())
	root, _ := s.UserRoot(7)
	ups := &Uploads{svc: s, m: map[string]*Upload{}}
	data := bytes.Repeat([]byte("0123456789"), 1000) // 10 000 bytes
	up, err := ups.Create(7, root, "/big.bin", int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ups.Get(8, up.ID); err == nil {
		t.Fatal("other user can see upload")
	}
	const chunk = 3000
	offs := []int64{9000, 3000, 0, 6000}
	for i, off := range offs {
		end := min(off+chunk, int64(len(data)))
		if i == 2 {
			if err := ups.Finish(up, root, false); !errors.Is(err, ErrIncomplete) {
				t.Fatalf("early finish: %v", err)
			}
		}
		if err := ups.WriteChunk(up, off, end-off, bytes.NewReader(data[off:end])); err != nil {
			t.Fatal(err)
		}
	}
	// re-sending a chunk (retry) must not double count
	if err := ups.WriteChunk(up, 0, chunk, bytes.NewReader(data[:chunk])); err != nil {
		t.Fatal(err)
	}
	if err := ups.WriteChunk(up, 9500, 1000, bytes.NewReader(data[:1000])); !errors.Is(err, ErrBadChunk) {
		t.Fatalf("out of range chunk: %v", err)
	}
	if err := ups.Finish(up, root, false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "big.bin"))
	if !bytes.Equal(got, data) {
		t.Fatal("assembled file differs")
	}
}
