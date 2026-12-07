//go:build linux || darwin || freebsd

package web

import (
	"io/fs"
	"syscall"
)

// addedTime is when a file last changed or arrived here: uploads keep the
// photo's own date as mtime, but the inode change time is the upload.
func addedTime(fi fs.FileInfo) int64 {
	t := fi.ModTime().Unix()
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		t = max(t, ctimeSec(st))
	}
	return t
}
