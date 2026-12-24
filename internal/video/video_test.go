package video

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestParseInfo(t *testing.T) {
	i, err := parseInfo(`Input #0, mov,mp4,m4a,3gp,3g2,mj2, from 'portrait.MOV':
  Duration: 00:01:04.07, start: 0.000000, bitrate: 3567 kb/s
  Stream #0:0[0x1](und): Video: hevc (Main 10) (hvc1 / 0x31637668), yuv420p10le(tv, bt2020nc/bt2020/arib-std-b67, progressive), 1920x1080 [SAR 1:1 DAR 16:9], 3481 kb/s, 30 fps, 30 tbr, 15360 tbn (default)
    Side data:
      Display Matrix: rotation of -90.00 degrees
  Stream #0:1[0x2](und): Audio: aac (LC) (mp4a / 0x6134706D), 44100 Hz, mono, fltp, 69 kb/s (default)`)
	if err != nil || i != (Info{Duration: 64.07, W: 1080, H: 1920, Codec: "hevc", Audio: "aac"}) {
		t.Fatalf("%+v %v", i, err)
	}
	if _, err := parseInfo("Stream #0:0: Audio: mp3, 44100 Hz"); err == nil {
		t.Fatal("a file without a picture was taken for a video")
	}
	if w, h := i.OutSize(1000); w != 562 || h != 1000 {
		t.Fatal(w, h)
	}
}

func service(t *testing.T) *Service {
	s := New(filepath.Join(t.TempDir(), "play"), t.TempDir())
	if !s.OK() {
		t.Skip("no ffmpeg here")
	}
	return s
}

// clip makes a film that is red for two seconds, then blue for two.
func clip(t *testing.T, name string, args ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	a := append([]string{"-loglevel", "error", "-f", "lavfi", "-i", "color=red:s=640x360:r=30:d=2", "-f", "lavfi", "-i", "color=blue:s=640x360:r=30:d=2",
		"-f", "lavfi", "-i", "sine=440:d=4", "-filter_complex", "[0][1]concat[v]", "-map", "[v]", "-map", "2", "-c:a", "aac", "-pix_fmt", "yuv420p"}, args...)
	if out, err := exec.Command("ffmpeg", append(a, p)...).CombinedOutput(); err != nil {
		t.Skipf("can't make a test film: %v %s", err, out)
	}
	return p
}

// at is the colour in the middle of the picture at a moment.
func at(t *testing.T, p, when string, x, y int) color.RGBA {
	t.Helper()
	out, err := exec.Command("ffmpeg", "-loglevel", "error", "-ss", when, "-i", p, "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(x, y).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255}
}

func wait(t *testing.T, s *Service, st Status, err error) Status {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		if st, err = s.Job(1, st.ID); err != nil {
			t.Fatal(err)
		}
		if st.State == "done" || st.State == "failed" {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("never finished")
	return st
}

func TestPlay(t *testing.T) {
	s := service(t)
	src := clip(t, "a.mov", "-c:v", "libx265", "-x265-params", "log-level=none", "-preset", "ultrafast")
	st, err := s.Play(1, src)
	if st = wait(t, s, st, err); st.State != "done" {
		t.Fatal(st)
	}
	st, err = s.Play(1, src)
	if err != nil || st.State != "ready" {
		t.Fatal(st, err)
	}
	// renamed: still there; another user's is not
	moved := filepath.Join(t.TempDir(), "b.mov")
	if err := os.Rename(src, moved); err != nil {
		t.Fatal(err)
	}
	p, ok := s.Ready(1, moved)
	if !ok {
		t.Fatal("lost after a rename")
	}
	if _, ok := s.Ready(2, moved); ok {
		t.Fatal("another user got it")
	}
	if i, err := s.Probe(context.Background(), p); err != nil || i.Codec != "h264" || i.W != 640 || i.Audio != "aac" {
		t.Fatalf("%+v %v", i, err)
	}
	s.Clean(time.Now().Add(keepFor + time.Hour))
	if _, ok := s.Ready(1, moved); ok {
		t.Fatal("old copy kept")
	}
	bad := filepath.Join(t.TempDir(), "bad.mp4")
	os.WriteFile(bad, []byte("not a video at all"), 0o600)
	st, err = s.Play(1, bad)
	if st = wait(t, s, st, err); st.State != "failed" || st.Error == "" {
		t.Fatal(st)
	}
}

func TestEdit(t *testing.T) {
	s := service(t)
	src := clip(t, "a.mp4", "-c:v", "libx264", "-g", "120")
	out := filepath.Join(t.TempDir(), "out.mp4")
	place := func(tmp string) (any, error) { return nil, os.Rename(tmp, out) }

	// only cut: exact, although the cut is far from a keyframe
	st, err := s.Edit(1, Edit{Src: src, Start: 1.5, End: 3}, place)
	if st = wait(t, s, st, err); st.State != "done" {
		t.Fatal(st)
	}
	i, err := s.Probe(context.Background(), out)
	if err != nil || i.Duration < 1.4 || i.Duration > 1.7 {
		t.Fatalf("%+v %v", i, err)
	}
	if c := at(t, out, "0.3", 320, 180); c.R < 200 {
		t.Fatal("should still be red", c)
	}
	if c := at(t, out, "0.8", 320, 180); c.B < 200 {
		t.Fatal("should be blue by now", c)
	}

	// a green caption from second 2 to 3 of the original
	cap := image.NewRGBA(image.Rect(0, 0, 100, 40))
	draw.Draw(cap, cap.Bounds(), image.NewUniform(color.RGBA{0, 255, 0, 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	png.Encode(&b, cap)
	st, err = s.Edit(1, Edit{Src: src, Start: 1, Edge: 320, Captions: []Caption{{PNG: b.Bytes(), X: 10, Y: 20, From: 2, To: 3}}}, place)
	if st = wait(t, s, st, err); st.State != "done" {
		t.Fatal(st)
	}
	if i, _ := s.Probe(context.Background(), out); i.W != 320 || i.H != 180 {
		t.Fatalf("%+v", i)
	}
	for when, green := range map[string]bool{"0.5": false, "1.5": true, "2.5": false} {
		if c := at(t, out, when, 50, 40); (c.G > 150 && c.R < 100 && c.B < 100) != green {
			t.Errorf("at %s: %v", when, c)
		}
	}
	if left, _ := os.ReadDir(s.tmp); len(left) != 0 {
		t.Error("temporary files left")
	}
}

func TestCancelAndPoster(t *testing.T) {
	s := service(t)
	src := clip(t, "a.mp4", "-c:v", "libx264")
	b, err := s.Poster(src)
	if err != nil {
		t.Fatal(err)
	}
	if img, err := jpeg.Decode(bytes.NewReader(b)); err != nil || img.Bounds().Dx() != 640 {
		t.Fatal(err)
	}
	s.run <- struct{}{} // something else is being made
	st, err := s.Edit(1, Edit{Src: src, Start: 1}, func(string) (any, error) { t.Error("made although stopped"); return nil, nil })
	if err != nil || st.State != "waiting" {
		t.Fatal(st, err)
	}
	if s.Cancel(2, st.ID) == nil {
		t.Fatal("another user stopped it")
	}
	if err := s.Cancel(1, st.ID); err != nil {
		t.Fatal(err)
	}
	if st = wait(t, s, st, nil); st.State != "failed" {
		t.Fatal(st)
	}
	<-s.run
}
