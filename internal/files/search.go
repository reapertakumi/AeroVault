package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"html"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SearchOptions narrows a search. A zero value matches everything.
type SearchOptions struct {
	Query   string // words; every word must match (any order)
	Type    string // "", "folders", or a Category ("photos", "videos", ...)
	From    int64  // modified at or after (unix seconds), 0 = any
	To      int64  // modified before (unix seconds), 0 = any
	MinSize int64  // bytes, 0 = any (files only)
	MaxSize int64  // bytes, 0 = any (files only)
	In      string // folder to search in, "/" = everywhere
	Content bool   // also look inside text files and documents
	Sort    string // "relevance" (default), "name", "date", "size"
	Limit   int    // results returned, default 500
}

// Hit is one search result.
type Hit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	Match   string `json:"match"`             // "name", "folder" (a parent folder matched) or "content"
	Snippet string `json:"snippet,omitempty"` // text around the match, for content hits
	score   int
}

type SearchResult struct {
	Hits      []Hit `json:"items"`
	Total     int   `json:"total"`
	Truncated bool  `json:"truncated"`
	// Content search stops after contentBudget bytes or contentTime; Partial
	// says it did, Scanned how many files it looked inside.
	ContentPartial bool `json:"contentPartial,omitempty"`
	ContentScanned int  `json:"contentScanned,omitempty"`
}

const (
	maxHits       = 5000
	maxTextSize   = 4 << 20  // plain-text files larger than this are not read
	maxOfficeSize = 50 << 20 // documents larger than this are not opened
	maxOfficeText = 8 << 20  // XML read from one document
	contentBudget = 512 << 20
	contentTime   = 10 * time.Second
)

var textExts = map[string]bool{}
var officeExts = map[string]bool{"docx": true, "xlsx": true, "pptx": true, "odt": true, "ods": true, "odp": true}

func init() {
	for _, e := range strings.Fields(`txt md markdown csv tsv log json xml yaml yml ini conf cfg toml env html htm css
		js mjs ts tsx jsx go py rb rs java kt swift c h cc cpp hpp cs php sh bash zsh bat ps1 sql srt vtt tex rtf
		properties gradle dockerfile makefile org rst adoc`) {
		textExts[e] = true
	}
}

// SearchContentKinds is shown in the UI so people know what "inside" covers.
const SearchContentKinds = "text, Markdown, CSV, code, Word, Excel, PowerPoint and OpenDocument files"

// Search walks root (a user's files) and returns matches, best first.
func (s *Service) Search(ctx context.Context, root string, o SearchOptions) (SearchResult, error) {
	res := SearchResult{Hits: []Hit{}}
	if o.Limit <= 0 {
		o.Limit = 500
	}
	start, err := Resolve(root, o.In)
	if err != nil {
		return res, err
	}
	if fi, err := os.Stat(start); err != nil || !fi.IsDir() {
		return res, ErrNotExist
	}
	root = filepath.Clean(root)
	words := strings.Fields(fold(o.Query))
	whole := strings.Join(words, " ")
	filtered := o.Type != "" || o.From > 0 || o.To > 0 || o.MinSize > 0 || o.MaxSize > 0
	if len(words) == 0 && !filtered {
		return res, nil
	}
	sizeFilter := o.MinSize > 0 || o.MaxSize > 0

	var inside []Hit // candidates for content search
	stop := errors.New("stop")
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == start {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ctx.Err() != nil {
			return stop
		}
		isDir := d.IsDir()
		switch {
		case o.Type == "folders" && !isDir, o.Type != "" && o.Type != "folders" && (isDir || Category(d.Name()) != o.Type):
			return nil
		case isDir && sizeFilter:
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		mt := info.ModTime().Unix()
		if (o.From > 0 && mt < o.From) || (o.To > 0 && mt >= o.To) {
			return nil
		}
		size := int64(0)
		if !isDir {
			size = info.Size()
			if (o.MinSize > 0 && size < o.MinSize) || (o.MaxSize > 0 && size > o.MaxSize) {
				return nil
			}
		}
		rel, _ := filepath.Rel(root, p)
		h := Hit{Path: "/" + filepath.ToSlash(rel), Name: d.Name(), IsDir: isDir, Size: size, MTime: mt}
		if len(words) == 0 {
			h.Match, h.score = "name", 1
		} else if sc := nameScore(fold(d.Name()), words, whole); sc > 0 {
			h.Match, h.score = "name", sc
		} else if containsAll(fold(path.Dir(h.Path)), words) {
			h.Match, h.score = "folder", 20
		} else {
			if o.Content && !isDir && contentKind(d.Name(), size) != "" && len(inside) < maxHits {
				inside = append(inside, h)
			}
			return nil
		}
		res.Total++
		if len(res.Hits) < maxHits {
			res.Hits = append(res.Hits, h)
		}
		return nil
	})
	if err != nil && err != stop {
		return res, err
	}

	if len(inside) > 0 && len(words) > 0 {
		deadline := time.Now().Add(contentTime)
		var spent int64
		for i, h := range inside {
			if ctx.Err() != nil || time.Now().After(deadline) || spent > contentBudget {
				res.ContentPartial = i < len(inside)
				break
			}
			text, n := readText(filepath.Join(root, filepath.FromSlash(h.Path)), h.Name)
			spent += n
			res.ContentScanned++
			if text == "" {
				continue
			}
			if snip, ok := findInText(text, words); ok {
				h.Match, h.Snippet, h.score = "content", snip, 10
				res.Total++
				if len(res.Hits) < maxHits {
					res.Hits = append(res.Hits, h)
				}
			}
		}
	}

	less := map[string]func(a, b Hit) bool{
		"name": func(a, b Hit) bool { return strings.ToLower(a.Name) < strings.ToLower(b.Name) },
		"date": func(a, b Hit) bool { return a.MTime > b.MTime },
		"size": func(a, b Hit) bool { return a.Size > b.Size },
	}[o.Sort]
	if less == nil {
		less = func(a, b Hit) bool {
			if a.score != b.score {
				return a.score > b.score
			}
			if a.IsDir != b.IsDir {
				return a.IsDir
			}
			return a.MTime > b.MTime
		}
	}
	sort.SliceStable(res.Hits, func(i, j int) bool { return less(res.Hits[i], res.Hits[j]) })
	if len(res.Hits) > o.Limit {
		res.Hits = res.Hits[:o.Limit]
	}
	res.Truncated = res.Total > len(res.Hits)
	return res, nil
}

// nameScore rates how well a (folded) file name matches: 0 = not at all.
func nameScore(name string, words []string, whole string) int {
	if !containsAll(name, words) {
		return 0
	}
	stem := strings.TrimSuffix(name, path.Ext(name))
	switch {
	case name == whole || stem == whole:
		return 100
	case strings.HasPrefix(name, whole):
		return 80
	}
	sc := 50
	if strings.Contains(name, whole) {
		sc = 65
	}
	// a bonus when words start at word boundaries ("trip" in "rome trip" beats "stripes")
	for _, w := range words {
		if i := strings.Index(name, w); i == 0 || (i > 0 && !isWordRune(rune(name[i-1]))) {
			sc += 4
		}
	}
	return sc
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func containsAll(s string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// fold lower-cases s and strips accents, keeping one rune per rune so that
// positions in the folded string map back to the original.
func fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		b.WriteRune(foldRune(r))
	}
	return b.String()
}

var accents = map[rune]rune{}

func init() {
	for base, list := range map[rune]string{
		'a': "àáâãäåāăą", 'c': "çćĉċč", 'd': "ďđ", 'e': "èéêëēĕėęě", 'g': "ĝğġģ", 'h': "ĥħ",
		'i': "ìíîïĩīĭįı", 'j': "ĵ", 'k': "ķ", 'l': "ĺļľŀł", 'n': "ñńņňŉ", 'o': "òóôõöøōŏő",
		'r': "ŕŗř", 's': "śŝşšß", 't': "ţťŧ", 'u': "ùúûüũūŭůűų", 'w': "ŵ", 'y': "ýÿŷ", 'z': "źżž",
	} {
		for _, r := range list {
			accents[r] = base
		}
	}
}

func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	if b, ok := accents[r]; ok {
		return b
	}
	return r
}

// contentKind says whether Search can look inside a file: "text", "office" or "".
func contentKind(name string, size int64) string {
	e := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	if e == "" {
		e = strings.ToLower(name) // Dockerfile, Makefile
	}
	switch {
	case textExts[e] && size <= maxTextSize:
		return "text"
	case officeExts[e] && size <= maxOfficeSize:
		return "office"
	}
	return ""
}

// readText returns the readable text of a file and the bytes read for it.
func readText(abs, name string) (string, int64) {
	fi, err := os.Stat(abs)
	if err != nil {
		return "", 0
	}
	switch contentKind(name, fi.Size()) {
	case "text":
		b, err := os.ReadFile(abs)
		if err != nil || bytes.IndexByte(b[:min(len(b), 8192)], 0) >= 0 || !utf8.Valid(b[:min(len(b), 8192)]) && !mostlyText(b) {
			return "", int64(len(b))
		}
		return string(b), int64(len(b))
	case "office":
		return officeText(abs)
	}
	return "", 0
}

func mostlyText(b []byte) bool {
	b = b[:min(len(b), 8192)]
	bad := 0
	for _, c := range b {
		if c < 9 || (c > 13 && c < 32) {
			bad++
		}
	}
	return bad*20 < len(b)
}

// officeText pulls the text out of Word/Excel/PowerPoint and OpenDocument
// files, which are zip archives of XML.
func officeText(abs string) (string, int64) {
	zr, err := zip.OpenReader(abs)
	if err != nil {
		return "", 0
	}
	defer zr.Close()
	var out strings.Builder
	var read int64
	for _, f := range zr.File {
		n := f.Name
		want := n == "word/document.xml" || n == "xl/sharedStrings.xml" || n == "content.xml" ||
			(strings.HasPrefix(n, "ppt/slides/slide") && strings.HasSuffix(n, ".xml")) ||
			(strings.HasPrefix(n, "word/") && (strings.HasPrefix(n, "word/header") || strings.HasPrefix(n, "word/footer")))
		if !want || read >= maxOfficeText {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, maxOfficeText-read))
		rc.Close()
		read += int64(len(b))
		stripTags(&out, b)
		out.WriteByte('\n')
	}
	return html.UnescapeString(out.String()), read
}

// stripTags writes the text between XML tags, with a space where tags were.
func stripTags(out *strings.Builder, b []byte) {
	in := false
	space := true
	for _, c := range b {
		switch {
		case c == '<':
			in = true
		case c == '>':
			in = false
			if !space {
				out.WriteByte(' ')
				space = true
			}
		case !in:
			out.WriteByte(c)
			space = c == ' '
		}
	}
}

// findInText reports whether every word occurs in text and returns about
// 140 characters around the first word.
func findInText(text string, words []string) (string, bool) {
	f := fold(text)
	first := -1
	for _, w := range words {
		i := strings.Index(f, w)
		if i < 0 {
			return "", false
		}
		if first < 0 || i < first {
			first = i
		}
	}
	at := utf8.RuneCountInString(f[:first])
	from := max(0, at-50)
	snip := runeSlice(text, from, at+90)
	snip = strings.Join(strings.Fields(snip), " ")
	if from > 0 {
		snip = "…" + snip
	}
	if at+90 < utf8.RuneCountInString(text) {
		snip += "…"
	}
	return snip, true
}

func runeSlice(s string, from, to int) string {
	i, start, end := 0, -1, len(s)
	for bi := range s {
		if i == from {
			start = bi
		}
		if i == to {
			end = bi
			break
		}
		i++
	}
	if start < 0 {
		return ""
	}
	return s[start:end]
}
