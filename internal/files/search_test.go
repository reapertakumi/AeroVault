package files

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func searchTree(t *testing.T) (*Service, string) {
	t.Helper()
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	w := func(rel string, data string, age time.Duration) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o750)
		os.WriteFile(p, []byte(data), 0o640)
		mt := time.Now().Add(-age)
		os.Chtimes(p, mt, mt)
	}
	w("Travel/Rome 2024/IMG_001.jpg", strings.Repeat("x", 3000), 400*24*time.Hour)
	w("Travel/Città di Roma.jpg", "x", time.Hour)
	w("Work/Budget 2024.txt", "rent 1200\ngroceries 300", 2*time.Hour)
	w("Work/notes.md", "Meeting with Giulia about the quarterly invoice", 3*24*time.Hour)
	w("Work/stripes.png", "x", time.Hour)
	w("Work/Rome trip.pdf", strings.Repeat("y", 2_000_000), time.Hour)
	w("bin/data.txt", "binary\x00stuff invoice", time.Hour)
	w(".hidden/secret invoice.txt", "invoice", time.Hour)

	// a Word file: a zip with word/document.xml
	f, _ := os.Create(filepath.Join(root, "Work", "Contract.docx"))
	zw := zip.NewWriter(f)
	x, _ := zw.Create("word/document.xml")
	x.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>The tenant pays the d&#233;posit &amp; fees</w:t></w:r></w:p><w:p><w:r><w:t>before moving in.</w:t></w:r></w:p></w:body></w:document>`))
	zw.Close()
	f.Close()
	return s, root
}

func names(r SearchResult) []string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

func TestSearch(t *testing.T) {
	s, root := searchTree(t)
	ctx := context.Background()
	run := func(o SearchOptions) SearchResult {
		t.Helper()
		r, err := s.Search(ctx, root, o)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	has := func(r SearchResult, want ...string) {
		t.Helper()
		got := strings.Join(names(r), ",")
		for _, w := range want {
			if !strings.Contains(","+got+",", ","+w+",") {
				t.Errorf("missing %s in %s", w, got)
			}
		}
	}

	// every word, any order, accents ignored; folder names count
	r := run(SearchOptions{Query: "2024 rome"})
	has(r, "/Travel/Rome 2024", "/Travel/Rome 2024/IMG_001.jpg")
	if r.Hits[0].Path != "/Travel/Rome 2024" || r.Hits[1].Match != "folder" {
		t.Errorf("ranking: %v (%+v)", names(r), r.Hits)
	}
	has(run(SearchOptions{Query: "citta"}), "/Travel/Città di Roma.jpg")
	has(run(SearchOptions{Query: "CITTÀ"}), "/Travel/Città di Roma.jpg")

	// word starts rank higher than matches inside words
	r = run(SearchOptions{Query: "trip"})
	if len(r.Hits) != 2 || r.Hits[0].Name != "Rome trip.pdf" {
		t.Errorf("trip: %v", names(r))
	}

	// filters with no words
	r = run(SearchOptions{Type: "photos"})
	if len(r.Hits) != 3 {
		t.Errorf("photos: %v", names(r))
	}
	r = run(SearchOptions{Type: "folders"})
	has(r, "/Travel", "/Work", "/Travel/Rome 2024")
	r = run(SearchOptions{Type: "photos", From: time.Now().Add(-24 * time.Hour).Unix()})
	if len(r.Hits) != 2 {
		t.Errorf("recent photos: %v", names(r))
	}
	r = run(SearchOptions{Query: "rome", To: time.Now().Add(-365 * 24 * time.Hour).Unix()})
	if got := names(r); len(got) != 1 || got[0] != "/Travel/Rome 2024/IMG_001.jpg" {
		t.Errorf("older than a year: %v", got)
	}
	r = run(SearchOptions{MinSize: 1 << 20})
	if got := names(r); len(got) != 1 || got[0] != "/Work/Rome trip.pdf" {
		t.Errorf("big files: %v", got)
	}
	r = run(SearchOptions{Query: "rome", In: "/Work"})
	if got := names(r); len(got) != 1 {
		t.Errorf("in /Work: %v", got)
	}
	r = run(SearchOptions{Type: "photos", Sort: "date"})
	if r.Hits[len(r.Hits)-1].Name != "IMG_001.jpg" {
		t.Errorf("sort by date: %v", names(r))
	}

	// nothing to search for
	if r := run(SearchOptions{}); len(r.Hits) != 0 {
		t.Errorf("empty search: %v", names(r))
	}

	// inside documents: text, Markdown, Word; never binary or hidden files
	r = run(SearchOptions{Query: "invoice"})
	if len(r.Hits) != 0 {
		t.Errorf("content searched without asking: %v", names(r))
	}
	r = run(SearchOptions{Query: "invoice giulia", Content: true})
	if got := names(r); len(got) != 1 || got[0] != "/Work/notes.md" || !strings.Contains(r.Hits[0].Snippet, "Giulia") {
		t.Errorf("content: %v %+v", got, r.Hits)
	}
	r = run(SearchOptions{Query: "deposit tenant", Content: true})
	if got := names(r); len(got) != 1 || got[0] != "/Work/Contract.docx" || !strings.Contains(r.Hits[0].Snippet, "dé") {
		t.Errorf("docx: %v %+v", got, r.Hits)
	}
	r = run(SearchOptions{Query: "groceries", Content: true, Type: "photos"})
	if len(r.Hits) != 0 {
		t.Errorf("type filter ignored for content: %v", names(r))
	}
	if _, err := s.Search(ctx, root, SearchOptions{Query: "x", In: "/nope"}); err == nil {
		t.Error("missing folder accepted")
	}
}

func TestFindInTextSnippet(t *testing.T) {
	text := strings.Repeat("filler ", 30) + "the Ünïcode word here " + strings.Repeat("tail ", 40)
	snip, ok := findInText(text, []string{"unicode"})
	if !ok || !strings.Contains(snip, "Ünïcode") || !strings.HasPrefix(snip, "…") || !strings.HasSuffix(snip, "…") {
		t.Fatalf("snippet %q", snip)
	}
}

// Content search used to collect at most 5000 candidates and silently skip
// the rest; now every file is looked at (within the time budget).
func TestSearchInsideManyFiles(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for i := 0; i < 6000; i++ {
		d := filepath.Join(root, "a", strings.Repeat("x", 1+i%30))
		os.MkdirAll(d, 0o750)
		os.WriteFile(filepath.Join(d, strconv.Itoa(i)+".txt"), []byte("nothing to see"), 0o640)
	}
	os.MkdirAll(filepath.Join(root, "z"), 0o750)
	os.WriteFile(filepath.Join(root, "z", "last.md"), []byte("the needle is here"), 0o640)
	r, err := s.Search(context.Background(), root, SearchOptions{Query: "needle", Content: true})
	if err != nil || r.Total != 1 || r.ContentScanned != 6001 || r.ContentPartial {
		t.Fatalf("got %d hits, scanned %d, partial %v, %v", r.Total, r.ContentScanned, r.ContentPartial, err)
	}
}

func TestXMLEntities(t *testing.T) {
	got := string(stripTags(nil, []byte(`<a>Tom &amp; Jerry &lt;3 &#233;t&#xE9; &bogus; &</a><b>x</b>`)))
	if got != "Tom & Jerry <3 été &bogus; & x " {
		t.Fatalf("%q", got)
	}
}
