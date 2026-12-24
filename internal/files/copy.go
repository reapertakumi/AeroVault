package files

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// copyBufs holds 256 KB buffers for writing uploads to disk. io.Copy's
// default 32 KB means 8x more write syscalls, which shows on a Pi's SD card
// or USB disk.
var copyBufs = sync.Pool{New: func() any { b := make([]byte, 256<<10); return &b }}

func copyBig(dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufs.Get().(*[]byte)
	defer copyBufs.Put(bp)
	// Hide ReaderFrom/WriterTo so CopyBuffer really uses our buffer.
	return io.CopyBuffer(struct{ io.Writer }{dst}, struct{ io.Reader }{src}, *bp)
}

// CopyItem copies a file or folder to a path that must be free. The copy is
// made out of sight and then put in its place, so a half-finished one is
// never seen. check is told how many bytes it takes before anything is
// written. Links are left out.
func (s *Service) CopyItem(ctx context.Context, userID int64, root, from, to string, check func(n int64) error) error {
	a, err := Resolve(root, from)
	if err != nil {
		return err
	}
	b, err := Resolve(root, to)
	if err != nil {
		return err
	}
	r := filepath.Clean(root)
	if a == r || b == r {
		return ErrBadPath
	}
	if strings.HasPrefix(b, a+string(filepath.Separator)) {
		return fmt.Errorf("%w: cannot copy a folder into itself", ErrBadPath)
	}
	if _, err := os.Lstat(a); err != nil {
		return err
	}
	if _, err := os.Lstat(b); err == nil {
		return ErrExists
	}
	var total int64
	err = filepath.WalkDir(a, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if err := check(total); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.TmpDir(), "copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "x")
	type stamp struct {
		path string
		at   time.Time
	}
	var folders []stamp
	err = filepath.WalkDir(a, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel(a, p)
		dst := filepath.Join(tmp, rel)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			folders = append(folders, stamp{dst, fi.ModTime()})
			return os.MkdirAll(dst, 0o750)
		case d.Type().IsRegular():
			if err := copyFile(p, dst); err != nil {
				return err
			}
			return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(folders) - 1; i >= 0; i-- { // after what is in them was written
		os.Chtimes(folders[i].path, folders[i].at, folders[i].at)
	}
	if _, err := os.Lstat(tmp); err != nil {
		return ErrBadPath // a link
	}
	s.placing.Lock()
	defer s.placing.Unlock()
	if err := os.MkdirAll(filepath.Dir(b), 0o750); err != nil {
		return err
	}
	if _, err := os.Lstat(b); err == nil {
		return ErrExists // someone was quicker
	}
	if err := os.Rename(tmp, b); err != nil {
		return err
	}
	s.InvalidateUsage(userID)
	return nil
}
