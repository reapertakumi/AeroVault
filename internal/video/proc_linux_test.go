package video

import (
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// A process that would take a whole core or more is held to its part, and
// never left paused.
func TestHold(t *testing.T) {
	cmd := exec.Command("sh", "-c", "while :; do :; done")
	stepAside(cmd)
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	defer func() {
		exec.Command("kill", "-9", "--", "-"+strconv.Itoa(cmd.Process.Pid)).Run()
		cmd.Wait()
	}()
	over := make(chan struct{})
	time.AfterFunc(2*time.Second, func() { close(over) })
	hold(cmd.Process.Pid, 50, over)
	used, ok := cpuTime(cmd.Process.Pid)
	if !ok || used > 1300*time.Millisecond || used < 500*time.Millisecond {
		t.Fatalf("worked %v in 2 s, want about 1 s", used)
	}
	time.Sleep(400 * time.Millisecond)
	if more, _ := cpuTime(cmd.Process.Pid); more <= used {
		t.Fatal("it is still paused")
	}
}
