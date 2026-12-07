package files

import (
	"context"
	"database/sql"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Index keeps the text of documents (the kinds Search can look inside) in a
// SQLite full-text index, so searching inside files is quick even on a Pi
// with thousands of documents. Files are indexed in the background: right
// after they are written, and by a sync pass that catches everything else
// (changes over WebDAV, moves, deletes). A file not indexed yet is simply
// read during the search, as before.
type Index struct {
	db    *sql.DB
	queue chan indexJob
}

type indexJob struct {
	userID   int64
	rel, abs string
}

const maxIndexText = 4 << 20 // folded text kept per file

func NewIndex(db *sql.DB) *Index {
	return &Index{db: db, queue: make(chan indexJob, 4096)}
}

// Update queues a file that was just written (rel in the user's files, abs
// on disk). It never blocks.
func (x *Index) Update(userID int64, rel, abs string) {
	if x == nil || contentKind(rel, 0) == "" {
		return
	}
	clean, err := CleanRel(rel)
	if err != nil {
		return
	}
	select {
	case x.queue <- indexJob{userID, clean, abs}:
	default: // the next sync pass picks it up
	}
}

// Run indexes queued files, and syncs the whole index after syncAfter and
// then every syncEvery. roots lists the users' file folders.
func (x *Index) Run(ctx context.Context, roots func() map[int64]string, syncAfter, syncEvery time.Duration) {
	var sc scanner
	t := time.NewTimer(syncAfter)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-x.queue:
			x.putJob(&sc, j)
		case <-t.C:
			start := time.Now()
			n, gone := x.sync(ctx, &sc, roots())
			if n > 0 || gone > 0 {
				log.Printf("search index: %d documents indexed, %d removed in %s", n, gone, time.Since(start).Round(time.Second))
			}
			t.Reset(syncEvery)
		}
	}
}

type docStamp struct{ size, mtime int64 }

func (x *Index) putJob(sc *scanner, j indexJob) {
	if fi, err := os.Stat(j.abs); err == nil && fi.Mode().IsRegular() {
		x.put(sc, j.userID, j.rel, j.abs, fi)
	}
}

// put (re)indexes one file.
func (x *Index) put(sc *scanner, userID int64, rel, abs string, fi os.FileInfo) {
	size, mt := fi.Size(), fi.ModTime().UnixNano()
	var id, oldSize, oldMt int64
	err := x.db.QueryRow(`SELECT id,size,mtime FROM content_docs WHERE user_id=? AND path=?`, userID, rel).Scan(&id, &oldSize, &oldMt)
	if err == nil && oldSize == size && oldMt == mt {
		return
	}
	var text string
	if contentKind(fi.Name(), size) != "" {
		b, _ := sc.read(abs, fi.Name(), size)
		sc.folded = foldBytes(sc.folded[:0], b)
		f := sc.folded
		if len(f) > maxIndexText {
			cut := maxIndexText
			for cut > 0 && !utf8.RuneStart(f[cut]) {
				cut--
			}
			f = f[:cut]
		}
		text = string(f)
	}
	tx, err := x.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if id != 0 {
		tx.Exec(`DELETE FROM content_fts WHERE rowid=?`, id)
		tx.Exec(`UPDATE content_docs SET size=?,mtime=? WHERE id=?`, size, mt, id)
	} else {
		res, err := tx.Exec(`INSERT INTO content_docs(user_id,path,size,mtime) VALUES(?,?,?,?)`, userID, rel, size, mt)
		if err != nil {
			return
		}
		id, _ = res.LastInsertId()
	}
	if _, err := tx.Exec(`INSERT INTO content_fts(rowid,text) VALUES(?,?)`, id, text); err != nil {
		log.Printf("search index %s: %v", rel, err)
		return
	}
	tx.Commit()
}

func (x *Index) remove(id int64) {
	x.db.Exec(`DELETE FROM content_fts WHERE rowid=?`, id)
	x.db.Exec(`DELETE FROM content_docs WHERE id=?`, id)
}

// sync indexes new and changed documents and forgets those that are gone.
func (x *Index) sync(ctx context.Context, sc *scanner, roots map[int64]string) (indexed, removed int) {
	type known struct {
		id int64
		docStamp
		seen bool
	}
	docs := map[int64]map[string]*known{}
	rows, err := x.db.Query(`SELECT id,user_id,path,size,mtime FROM content_docs`)
	if err != nil {
		return
	}
	for rows.Next() {
		var k known
		var uid int64
		var p string
		if rows.Scan(&k.id, &uid, &p, &k.size, &k.mtime) == nil {
			if docs[uid] == nil {
				docs[uid] = map[string]*known{}
			}
			docs[uid][p] = &k
		}
	}
	rows.Close()
	for userID, root := range roots {
		root = filepath.Clean(root)
		mine := docs[userID]
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.HasPrefix(d.Name(), ".") && p != root {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || contentKind(d.Name(), 0) == "" {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = "/" + filepath.ToSlash(rel)
			if k := mine[rel]; k != nil {
				k.seen = true
				if k.size == fi.Size() && k.mtime == fi.ModTime().UnixNano() {
					return nil
				}
			}
			x.put(sc, userID, rel, p, fi)
			indexed++
			// let queued uploads through between files
			for {
				select {
				case j := <-x.queue:
					x.putJob(sc, j)
					continue
				default:
				}
				break
			}
			return nil
		})
		if ctx.Err() != nil {
			return
		}
	}
	for userID, m := range docs {
		_, live := roots[userID]
		for _, k := range m {
			if !k.seen || !live {
				x.remove(k.id)
				removed++
			}
		}
	}
	return
}

// searchIndex is what a search needs from the index for one user.
type searchIndex struct {
	docs   map[string]docStamp // indexed files and the version indexed
	hits   map[string]bool     // indexed files that contain every word
	usable bool                // hits can rule files out (some word is 3+ letters)
}

func (x *Index) lookup(userID int64, words []string) *searchIndex {
	if x == nil || userID == 0 {
		return nil
	}
	si := &searchIndex{docs: map[string]docStamp{}, hits: map[string]bool{}}
	rows, err := x.db.Query(`SELECT path,size,mtime FROM content_docs WHERE user_id=?`, userID)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var p string
		var st docStamp
		if rows.Scan(&p, &st.size, &st.mtime) == nil {
			si.docs[p] = st
		}
	}
	rows.Close()
	var terms []string
	for _, w := range words {
		if utf8.RuneCountInString(w) >= 3 { // trigrams: shorter words cannot be looked up
			terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		}
	}
	if len(terms) == 0 {
		return si
	}
	rows, err = x.db.Query(`SELECT d.path FROM content_fts f JOIN content_docs d ON d.id=f.rowid
		WHERE content_fts MATCH ? AND d.user_id=?`, strings.Join(terms, " AND "), userID)
	if err != nil {
		log.Printf("search index: %v", err)
		return si
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			si.hits[p] = true
		}
	}
	si.usable = rows.Err() == nil
	return si
}
