package video

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

// ffmpeg stopped for want of memory gets another try, and big videos are not
// read for a preview while one is encoded.
func TestShortOfMemory(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ffmpeg")
	os.WriteFile(bin, []byte("#!/bin/sh\necho x >> "+dir+"/runs\n[ $(wc -l < "+dir+"/runs) -ge $LAST ] || kill -9 $$\n"), 0o755)
	defer func(d time.Duration) { retryAfter = d }(retryAfter)
	retryAfter = time.Millisecond
	s := &Service{bin: bin, share: 80, run: make(chan struct{}, 1), poster: make(chan struct{}, 1), info: map[string]Info{}}
	t.Setenv("LAST", "2")
	if err := s.exec(context.Background(), 1, nil); err != nil {
		t.Fatal(err)
	}
	os.Remove(dir + "/runs")
	t.Setenv("LAST", "9")
	if err := s.exec(context.Background(), 1, nil); err != ErrMemory {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dir + "/runs"); len(b) != 6 {
		t.Fatalf("tried %d times, want 3", len(b)/2)
	}

	f := filepath.Join(dir, "a.mov")
	os.WriteFile(f, []byte("a"), 0o644)
	key, _ := contentKey(f)
	s.info[key] = Info{W: 1920, H: 1080}
	end := s.encoding(Info{W: 3840, H: 2160})
	if _, err := s.Poster(f); err != ErrLater {
		t.Fatal(err)
	}
	end()
	if _, err := s.Poster(f); err == ErrLater {
		t.Fatal("still later")
	}
}
