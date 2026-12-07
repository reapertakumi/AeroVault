package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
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
	UserID  int64  // whose index to use (0: no index, read the files)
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

	contentOn := o.Content && len(words) > 0
	var idx *searchIndex
	if contentOn {
		idx = s.Index.lookup(o.UserID, words)
	}
	deadline := time.Now().Add(contentTime)
	var spent int64
	var sc scanner                // buffers reused for every document read
	dirMatch := map[string]bool{} // folder path matches, worked out once per folder
	stop := errors.New("stop")
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == start {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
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
		case o.Type == "folders" && !isDir, o.Type != "" && o.Type != "folders" && (isDir || Category(name) != o.Type):
			return nil
		case isDir && sizeFilter:
			return nil
		}
		// Match on the name first: it needs no disk access.
		match, score := "", 0
		if len(words) == 0 {
			match, score = "name", 1
		} else if ns := nameScore(fold(name), words, whole); ns > 0 {
			match, score = "name", ns
		} else {
			dir := filepath.Dir(p)
			m, ok := dirMatch[dir]
			if !ok {
				rel, _ := filepath.Rel(root, dir)
				m = containsAll(fold(filepath.ToSlash(rel)), words)
				dirMatch[dir] = m
			}
			if m {
				match, score = "folder", 20
			}
		}
		if match == "" && !(contentOn && !isDir && contentKind(name, 0) != "") {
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
		snippet := ""
		if match == "" {
			// Look inside, within the time and read budget.
			if contentKind(name, size) == "" {
				return nil
			}
			if idx != nil {
				rel, _ := filepath.Rel(root, p)
				rel = "/" + filepath.ToSlash(rel)
				st, indexed := idx.docs[rel]
				fresh := indexed && st.size == size && st.mtime == info.ModTime().UnixNano()
				if fresh && idx.usable && !idx.hits[rel] {
					return nil // the index says the words are not in it
				}
				if fresh {
					// a hit: read it for the snippet (and to be sure), whatever the budget
					text, _ := sc.read(p, name, size)
					snip, ok := sc.find(text, words)
					if !ok {
						return nil
					}
					match, score, snippet = "content", 10, snip
					goto found
				}
				s.Index.Update(o.UserID, rel, p) // not indexed yet: next time it will be
			}
			if time.Now().After(deadline) || spent > contentBudget {
				res.ContentPartial = true
				return nil
			}
			text, n := sc.read(p, name, size)
			spent += n
			res.ContentScanned++
			snip, ok := sc.find(text, words)
			if !ok {
				return nil
			}
			match, score, snippet = "content", 10, snip
		}
	found:
		rel, _ := filepath.Rel(root, p)
		res.Total++
		if len(res.Hits) < maxHits {
			res.Hits = append(res.Hits, Hit{Path: "/" + filepath.ToSlash(rel), Name: name, IsDir: isDir, Size: size, MTime: mt,
				Match: match, Snippet: snippet, score: score})
		}
		return nil
	})
	if err != nil && err != stop {
		return res, err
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
	ascii := true
	for i := 0; i < len(s) && ascii; i++ {
		ascii = s[i] < utf8.RuneSelf
	}
	if ascii {
		return strings.ToLower(s) // allocates only if there is a capital
	}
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

// scanner reads documents for content search, reusing its buffers so that
// looking inside thousands of files does not allocate for each one.
type scanner struct {
	buf, folded, text []byte
	xml               bytes.Buffer
}

// read returns the readable text of a file (valid until the next call) and
// the bytes read for it.
func (sc *scanner) read(abs, name string, size int64) ([]byte, int64) {
	switch contentKind(name, size) {
	case "text":
		f, err := os.Open(abs)
		if err != nil {
			return nil, 0
		}
		defer f.Close()
		if int64(cap(sc.buf)) < size {
			sc.buf = make([]byte, size)
		}
		b := sc.buf[:size]
		n, _ := io.ReadFull(f, b)
		b = b[:n]
		head := b[:min(len(b), 8192)]
		if bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(head) && !mostlyText(b) {
			return nil, int64(n)
		}
		return b, int64(n)
	case "office":
		return sc.office(abs)
	}
	return nil, 0
}

// readText is read with a throwaway scanner (for tests and one-offs).
func readText(abs, name string) (string, int64) {
	fi, err := os.Stat(abs)
	if err != nil {
		return "", 0
	}
	var sc scanner
	b, n := sc.read(abs, name, fi.Size())
	return string(b), n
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

// office pulls the text out of Word/Excel/PowerPoint and OpenDocument
// files, which are zip archives of XML. The result lives in the scanner's
// buffers until the next read.
func (sc *scanner) office(abs string) ([]byte, int64) {
	zr, err := zip.OpenReader(abs)
	if err != nil {
		return nil, 0
	}
	defer zr.Close()
	sc.text = sc.text[:0]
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
		sc.xml.Reset()
		m, _ := sc.xml.ReadFrom(io.LimitReader(rc, maxOfficeText-read))
		rc.Close()
		read += m
		sc.text = stripTags(sc.text, sc.xml.Bytes())
		sc.text = append(sc.text, '\n')
	}
	return sc.text, read
}

// officeText is office with a throwaway scanner.
func officeText(abs string) (string, int64) {
	var sc scanner
	b, n := sc.office(abs)
	return string(b), n
}

// stripTags appends the text between XML tags to dst, with a space where
// tags were and XML character references decoded.
func stripTags(dst, b []byte) []byte {
	in := false
	space := true
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case c == '<':
			in = true
		case c == '>':
			in = false
			if !space {
				dst = append(dst, ' ')
				space = true
			}
		case in:
		case c == '&':
			if r, n := xmlEntity(b[i:]); n > 0 {
				dst = utf8.AppendRune(dst, r)
				i += n - 1
			} else {
				dst = append(dst, c)
			}
			space = false
		default:
			dst = append(dst, c)
			space = c == ' '
		}
	}
	return dst
}

// xmlEntity decodes &amp; &lt; &gt; &quot; &apos; &#NN; and &#xNN; at the
// start of b, returning the rune and how many bytes it took (0 = none).
func xmlEntity(b []byte) (rune, int) {
	end := bytes.IndexByte(b[:min(len(b), 12)], ';')
	if end < 2 {
		return 0, 0
	}
	name := string(b[1:end])
	switch name {
	case "amp":
		return '&', end + 1
	case "lt":
		return '<', end + 1
	case "gt":
		return '>', end + 1
	case "quot":
		return '"', end + 1
	case "apos":
		return '\'', end + 1
	}
	if name[0] == '#' {
		base, digits := 10, name[1:]
		if len(digits) > 0 && (digits[0] == 'x' || digits[0] == 'X') {
			base, digits = 16, digits[1:]
		}
		if v, err := strconv.ParseUint(digits, base, 32); err == nil && v > 0 && v <= unicode.MaxRune {
			return rune(v), end + 1
		}
	}
	return 0, 0
}

// find reports whether every word occurs in text and returns about 140
// characters around the first one.
func (sc *scanner) find(text []byte, words []string) (string, bool) {
	if len(text) == 0 {
		return "", false
	}
	sc.folded = foldBytes(sc.folded[:0], text)
	f := sc.folded
	first := -1
	for _, w := range words {
		i := bytes.Index(f, []byte(w))
		if i < 0 {
			return "", false
		}
		if first < 0 || i < first {
			first = i
		}
	}
	at := utf8.RuneCount(f[:first])
	from := max(0, at-50)
	// only the window is turned into a string
	snip := runeSlice(text, from, at+90)
	more := len(text) > len(snip) && utf8.RuneCount(text) > at+90
	out := strings.Join(strings.Fields(string(snip)), " ")
	if from > 0 {
		out = "…" + out
	}
	if more {
		out += "…"
	}
	return out, true
}

func findInText(text string, words []string) (string, bool) {
	var sc scanner
	return sc.find([]byte(text), words)
}

// foldBytes appends the folded form of b to dst, one rune for one rune.
func foldBytes(dst, b []byte) []byte {
	for len(b) > 0 {
		c := b[0]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			dst = append(dst, c)
			b = b[1:]
			continue
		}
		r, n := utf8.DecodeRune(b)
		dst = utf8.AppendRune(dst, foldRune(r))
		b = b[n:]
	}
	return dst
}

func runeSlice(b []byte, from, to int) []byte {
	i, start, end := 0, -1, len(b)
	for bi := 0; bi < len(b); {
		if i == from {
			start = bi
		}
		if i == to {
			end = bi
			break
		}
		_, n := utf8.DecodeRune(b[bi:])
		bi += n
		i++
	}
	if start < 0 {
		return nil
	}
	return b[start:end]
}
