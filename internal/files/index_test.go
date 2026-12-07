package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/db"
)

func TestSearchWithIndex(t *testing.T) {
	s, root := searchTree(t)
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.Index = NewIndex(d)
	ctx := context.Background()
	var sc scanner
	n, _ := s.Index.sync(ctx, &sc, map[int64]string{1: root})
	if n != 4 { // Budget, notes, Contract.docx, bin/data.txt (binary: indexed as empty)
		t.Fatalf("indexed %d documents", n)
	}
	search := func(q string) []string {
		t.Helper()
		r, err := s.Search(ctx, root, SearchOptions{Query: q, Content: true, In: "/", UserID: 1})
		if err != nil {
			t.Fatal(err)
		}
		return names(r)
	}
	if got := search("quarterly giulia"); len(got) != 1 || got[0] != "/Work/notes.md" {
		t.Fatalf("notes: %v", got)
	}
	if got := search("DEPOSIT tenant"); len(got) != 1 || got[0] != "/Work/Contract.docx" {
		t.Fatalf("docx with accents and capitals: %v", got)
	}
	if got := search("uarter"); len(got) != 1 {
		t.Fatalf("part of a word: %v", got)
	}
	if got := search("invoice"); len(got) != 1 { // the binary file and the hidden folder do not count
		t.Fatalf("invoice: %v", got)
	}

	// a changed file is read again until it is re-indexed
	p := filepath.Join(root, "Work", "notes.md")
	os.WriteFile(p, []byte("now about the yearly party"), 0o640)
	later := time.Now().Add(time.Minute)
	os.Chtimes(p, later, later)
	if got := search("yearly party"); len(got) != 1 {
		t.Fatalf("changed file not found: %v", got)
	}
	s.Index.putJob(&sc, <-s.Index.queue) // the search queued it
	if got := search("yearly party"); len(got) != 1 {
		t.Fatalf("after re-index: %v", got)
	}
	if got := search("quarterly"); len(got) != 0 {
		t.Fatalf("old text still found: %v", got)
	}

	// deleted files leave the index on the next sync
	os.Remove(p)
	if _, gone := s.Index.sync(ctx, &sc, map[int64]string{1: root}); gone != 1 {
		t.Fatalf("removed %d", gone)
	}
	var docs int
	d.QueryRow(`SELECT COUNT(*) FROM content_docs`).Scan(&docs)
	if docs != 3 {
		t.Fatalf("%d docs left", docs)
	}
	// a removed user's documents go too
	if _, gone := s.Index.sync(ctx, &sc, map[int64]string{}); gone != 3 {
		t.Fatalf("removed %d for a deleted user", gone)
	}
}
