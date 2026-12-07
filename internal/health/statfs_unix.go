//go:build linux || darwin || freebsd

package health

import "syscall"

func statfs(p string) (total, free int64, dev uint64, ok bool) {
	var s syscall.Statfs_t
	if syscall.Statfs(p, &s) != nil {
		return 0, 0, 0, false
	}
	var st syscall.Stat_t
	if syscall.Stat(p, &st) == nil {
		dev = uint64(st.Dev)
	}
	return int64(s.Blocks) * int64(s.Bsize), int64(s.Bavail) * int64(s.Bsize), dev, true
}
