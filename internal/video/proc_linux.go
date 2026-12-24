package video

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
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

// cpuTime is how long a process has worked, all its threads together.
func cpuTime(pid int) (time.Duration, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:]) // the name can hold spaces
	if len(f) < 13 {
		return 0, false
	}
	user, err1 := strconv.ParseInt(f[11], 10, 64)
	sys, err2 := strconv.ParseInt(f[12], 10, 64)
	return time.Duration(user+sys) * 10 * time.Millisecond, err1 == nil && err2 == nil // in 1/100 s on Linux
}

// hold keeps a process at share percent of one CPU core until over is
// closed: when it has used up its part it is paused for a moment. It always
// leaves the process running.
func hold(pid int, share float64, over <-chan struct{}) {
	if share <= 0 {
		return
	}
	const step = 40 * time.Millisecond
	tick := time.NewTicker(step)
	defer tick.Stop()
	paused := false
	defer func() {
		if paused {
			syscall.Kill(-pid, syscall.SIGCONT)
		}
	}()
	last, ok := cpuTime(pid)
	at := time.Now()
	var debt time.Duration // worked more than its part
	for ok {
		select {
		case <-over:
			return
		case <-tick.C:
		}
		var used time.Duration
		if used, ok = cpuTime(pid); !ok {
			return
		}
		now := time.Now()
		// time it did not use (waiting for the disk) is not saved up
		debt = max(0, debt+used-last-time.Duration(float64(now.Sub(at))*share/100))
		last, at = used, now
		if pause := debt > 0; pause != paused {
			sig := syscall.SIGCONT
			if pause {
				sig = syscall.SIGSTOP
			}
			if syscall.Kill(-pid, sig) != nil {
				return
			}
			paused = pause
		}
	}
}
