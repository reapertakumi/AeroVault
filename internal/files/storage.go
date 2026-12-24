package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Storage categories, by file extension.
var categories = map[string][]string{
	"photos":    {"jpg", "jpeg", "png", "gif", "webp", "bmp", "avif", "heic", "heif", "tif", "tiff", "raw", "dng", "cr2", "cr3", "nef", "arw", "orf", "rw2", "svg", "psd"},
	"videos":    {"mp4", "m4v", "mov", "webm", "mkv", "avi", "wmv", "flv", "mpg", "mpeg", "3gp", "ogv", "mts", "m2ts", "ts"},
	"music":     {"mp3", "m4a", "aac", "flac", "wav", "ogg", "opus", "wma", "aiff", "alac", "mid"},
	"documents": {"pdf", "doc", "docx", "odt", "rtf", "txt", "md", "pages", "xls", "xlsx", "ods", "csv", "numbers", "ppt", "pptx", "odp", "key", "epub", "mobi", "json", "xml", "html", "htm"},
	"archives":  {"zip", "rar", "7z", "tar", "gz", "tgz", "zst", "xz", "bz2", "iso", "img", "dmg"},
}

var extCategory = func() map[string]string {
	m := map[string]string{}
	for c, exts := range categories {
		for _, e := range exts {
			m[e] = c
		}
	}
	return m
}()

// Category returns photos, videos, music, documents, archives or other.
func Category(name string) string {
	if c, ok := extCategory[strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")]; ok {
		return c
	}
	return "other"
}

// CategoryStat is the size of one category.
type CategoryStat struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
}

// FileInfo is a file found while scanning.
type FileInfo struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	Starred bool   `json:"starred,omitempty"`
}

// Breakdown is what a user's files are made of.
type Breakdown struct {
	Categories []CategoryStat `json:"categories"`
	Files      int            `json:"files"`
	Folders    int            `json:"folders"`
	Bytes      int64          `json:"bytes"`
	Largest    []FileInfo     `json:"largest"`
}

// Breakdown walks a user's files once and sums them up by category.
func (s *Service) Breakdown(ctx context.Context, root string) (*Breakdown, error) {
	b := &Breakdown{Largest: []FileInfo{}}
	cats := map[string]*CategoryStat{}
	for _, c := range []string{"videos", "photos", "music", "documents", "archives", "other"} {
		cats[c] = &CategoryStat{Name: c}
	}
	root = filepath.Clean(root)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if p != root {
				b.Folders++
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		c := cats[Category(d.Name())]
		c.Bytes += fi.Size()
		c.Files++
		b.Files++
		b.Bytes += fi.Size()
		// keep the 10 largest
		if len(b.Largest) < 10 || fi.Size() > b.Largest[len(b.Largest)-1].Size {
			rel := filepath.ToSlash(strings.TrimPrefix(p, root))
			b.Largest = append(b.Largest, FileInfo{Path: rel, Size: fi.Size(), ModTime: fi.ModTime().Unix()})
			sort.Slice(b.Largest, func(i, j int) bool { return b.Largest[i].Size > b.Largest[j].Size })
			if len(b.Largest) > 10 {
				b.Largest = b.Largest[:10]
			}
		}
		return nil
	})
	for _, c := range []string{"videos", "photos", "music", "documents", "archives", "other"} {
		b.Categories = append(b.Categories, *cats[c])
	}
	return b, err
}

// DupGroup is a set of files with the same content.
type DupGroup struct {
	Size  int64      `json:"size"`
	Files []FileInfo `json:"files"`
}

// Duplicates finds files with identical content. Files are grouped by size
// first, then by a hash of their first 64 KB, and only files that still
// match are hashed in full, so most of the disk is never read. Hashes are
// cached by path, size and time, so a second scan is quick.
type Duplicates struct {
	mu    sync.Mutex // one scan at a time: it is disk-heavy on a Pi
	cmu   sync.Mutex
	cache map[string]hashEntry
}

type hashEntry struct {
	size, mtime int64
	head, full  string
}

func NewDuplicates() *Duplicates { return &Duplicates{cache: map[string]hashEntry{}} }

const minDupSize = 1 << 10 // smaller files are not worth the bother

func (dp *Duplicates) Find(ctx context.Context, root string) (groups []DupGroup, wasted int64, err error) {
	dp.mu.Lock()
	defer dp.mu.Unlock()
	root = filepath.Clean(root)
	bySize := map[int64][]FileInfo{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fi, err := d.Info(); err == nil && fi.Size() >= minDupSize && !junk(d.Name()) {
			rel := filepath.ToSlash(strings.TrimPrefix(p, root))
			bySize[fi.Size()] = append(bySize[fi.Size()], FileInfo{Path: rel, Size: fi.Size(), ModTime: fi.ModTime().Unix()})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	groups = []DupGroup{}
	for size, list := range bySize {
		if len(list) < 2 {
			continue
		}
		byHead := map[string][]FileInfo{}
		for _, f := range list {
			if h := dp.hash(root, f, false); h != "" {
				byHead[h] = append(byHead[h], f)
			}
		}
		for _, same := range byHead {
			if len(same) < 2 {
				continue
			}
			byFull := map[string][]FileInfo{}
			for _, f := range same {
				if ctx.Err() != nil {
					return nil, 0, ctx.Err()
				}
				if h := dp.hash(root, f, true); h != "" {
					byFull[h] = append(byFull[h], f)
				}
			}
			for _, g := range byFull {
				if len(g) > 1 {
					sort.Slice(g, func(i, j int) bool { return g[i].Path < g[j].Path })
					groups = append(groups, DupGroup{Size: size, Files: g})
					wasted += size * int64(len(g)-1)
				}
			}
		}
	}
	sort.Slice(groups, func(i, j int) bool {
		wi, wj := groups[i].Size*int64(len(groups[i].Files)-1), groups[j].Size*int64(len(groups[j].Files)-1)
		if wi != wj {
			return wi > wj
		}
		return groups[i].Files[0].Path < groups[j].Files[0].Path
	})
	if len(groups) > 300 {
		groups = groups[:300]
	}
	return groups, wasted, nil
}

func (dp *Duplicates) hash(root string, f FileInfo, full bool) string {
	key := root + "\x00" + f.Path
	dp.cmu.Lock()
	e, ok := dp.cache[key]
	dp.cmu.Unlock()
	if !ok || e.size != f.Size || e.mtime != f.ModTime {
		e = hashEntry{size: f.Size, mtime: f.ModTime}
	}
	if (full && e.full != "") || (!full && e.head != "") {
		if full {
			return e.full
		}
		return e.head
	}
	fh, err := os.Open(filepath.Join(root, filepath.FromSlash(f.Path)))
	if err != nil {
		return ""
	}
	defer fh.Close()
	h := sha256.New()
	var r io.Reader = fh
	if !full {
		r = io.LimitReader(fh, 64<<10)
	}
	if _, err := io.Copy(h, r); err != nil {
		return ""
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if full {
		e.full = sum
	} else {
		e.head = sum
	}
	dp.cmu.Lock()
	if len(dp.cache) > 200000 { // bound memory
		clear(dp.cache)
	}
	dp.cache[key] = e
	dp.cmu.Unlock()
	return sum
}
