//go:build unix

package offsite

import (
	"os"
	"syscall"
)

// lock keeps two processes (the server and "aerovault backup") from working
// on the copy at the same time. It goes away with the process.
func lock(path string) (unlock func(), ok bool) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == syscall.EWOULDBLOCK {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}
