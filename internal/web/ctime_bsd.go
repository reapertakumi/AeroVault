//go:build darwin || freebsd

package web

import "syscall"

func ctimeSec(st *syscall.Stat_t) int64 { return int64(st.Ctimespec.Sec) }
