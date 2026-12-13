package web

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/reapertakumi/aerovault/internal/files"
)

const (
	unzipMaxEntries = 200000
	unzipMaxRatio   = 200 // a file that grows more than this is a zip bomb
)

var errBomb = errors.New("this zip unpacks to far more than it says: not extracting it")

// handleUnzip: POST /api/files/unzip {path} extracts a .zip next to it, into
// a new folder named after it. Names that would land outside that folder
// (zip slip) and links are skipped; sizes are checked against the quota and
// enforced while writing, so a zip bomb cannot fill the disk.
func (s *Server) handleUnzip(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	root, ok := s.userRoot(w, r)
	if !ok {
		return
	}
	var req pathReq
	if !readJSON(w, r, &req) {
		return
	}
	rel, err := files.CleanRel(req.Path)
	if err != nil {
		fileErr(w, err)
		return
	}
	abs, _ := files.Resolve(root, rel)
	zr, err := zip.OpenReader(abs)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, "not a zip file, or it is damaged")
		return
	}
	defer zr.Close()
	if len(zr.File) > unzipMaxEntries {
		jsonErr(w, http.StatusBadRequest, fmt.Sprintf("too many entries (more than %d)", unzipMaxEntries))
		return
	}
	var total uint64
	for _, f := range zr.File {
		total += f.UncompressedSize64
	}
	if total > 1<<62 {
		jsonErr(w, http.StatusBadRequest, errBomb.Error())
		return
	}
	if err := s.Files.CheckQuota(u.ID, u.QuotaBytes, int64(total)); err != nil {
		fileErr(w, err)
		return
	}
	dir := path.Dir(rel)
	name := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	dirAbs, _ := files.Resolve(root, dir)
	name = freeName(dirAbs, name)
	destRel := path.Join(dir, name)
	destAbs, err := files.Resolve(root, destRel)
	if err != nil {
		fileErr(w, err)
		return
	}
	if err := os.Mkdir(destAbs, 0o750); err != nil {
		fileErr(w, err)
		return
	}
	n, skipped, err := extract(r, zr, destAbs)
	s.Files.InvalidateUsage(u.ID)
	if err != nil {
		os.RemoveAll(destAbs)
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.act(r, "unzip", rel, destRel, int64(total))
	go s.indexTree(u.ID, root, destRel)
	writeJSON(w, http.StatusOK, map[string]any{"folder": destRel, "files": n, "skipped": skipped})
}

// zipName decodes an entry's name: UTF-8 if flagged or valid, else the old
// DOS code page Windows' built-in zip uses.
func zipName(f *zip.File) string {
	if !f.NonUTF8 && utf8.ValidString(f.Name) {
		return f.Name
	}
	var b strings.Builder
	for i := 0; i < len(f.Name); i++ {
		if c := f.Name[i]; c < 0x80 {
			b.WriteByte(c)
		} else {
			b.WriteRune(cp437[c-0x80])
		}
	}
	return b.String()
}

// cp437 is the upper half of code page 437.
var cp437 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")

func extract(r *http.Request, zr *zip.ReadCloser, dest string) (n, skipped int, err error) {
	for _, f := range zr.File {
		if err := r.Context().Err(); err != nil {
			return n, skipped, err
		}
		name := strings.ReplaceAll(zipName(f), `\`, "/")
		clean, err := files.CleanRel(name)
		if err != nil || clean == "/" || strings.HasPrefix(path.Base(name), "__MACOSX") || strings.Contains(name, "__MACOSX/") {
			skipped++
			continue
		}
		bad := false
		for _, seg := range strings.Split(strings.Trim(clean, "/"), "/") {
			if !files.ValidName(seg) {
				bad = true
			}
		}
		target, rerr := files.Resolve(dest, clean)
		if bad || rerr != nil {
			skipped++
			continue
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o750); err != nil {
				return n, skipped, err
			}
			continue
		case !mode.IsRegular():
			skipped++ // links and devices
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return n, skipped, err
		}
		if err := writeEntry(f, target); err != nil {
			return n, skipped, fmt.Errorf("%s: %w", name, err)
		}
		os.Chtimes(target, f.Modified, f.Modified)
		n++
	}
	return n, skipped, nil
}

func writeEntry(f *zip.File, target string) error {
	if f.CompressedSize64 > 0 && f.UncompressedSize64/f.CompressedSize64 > unzipMaxRatio && f.UncompressedSize64 > 64<<20 {
		return errBomb
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	// never write more than the entry says it holds
	w, err := io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && uint64(w) > f.UncompressedSize64 {
		err = errBomb
	}
	if err != nil {
		os.Remove(target)
	}
	return err
}

// indexTree makes thumbnails and search entries for files that appeared
// all at once (an extracted zip).
func (s *Server) indexTree(userID int64, root, rel string) {
	base, err := files.Resolve(root, rel)
	if err != nil {
		return
	}
	filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		r, _ := filepath.Rel(root, p)
		s.written(userID, "/"+filepath.ToSlash(r), p)
		return nil
	})
}
