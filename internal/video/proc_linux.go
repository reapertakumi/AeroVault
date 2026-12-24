package video

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// stepAside puts ffmpeg in a group of its own, so started can set the
// priority of all its threads.
func stepAside(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// started makes ffmpeg yield to everything else, and the one the system
// stops when the container runs out of memory, not AeroVault.
func started(pid int) {
	syscall.Setpriority(syscall.PRIO_PGRP, pid, 10)
	os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("900"), 0o644)
}

// killed: stopped from outside, as when memory runs out.
func killed(err error) bool {
	var e *exec.ExitError
	if !errors.As(err, &e) {
		return false
	}
	st, ok := e.Sys().(syscall.WaitStatus)
	return ok && st.Signaled() && st.Signal() == syscall.SIGKILL
}
