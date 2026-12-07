//go:build !(linux || darwin || freebsd)

package health

func statfs(string) (total, free int64, dev uint64, ok bool) { return 0, 0, 0, false }
