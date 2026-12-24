package thumbs

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func writeJPEG(t *testing.T, path string, w, h int, exif []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if exif != nil { // insert an APP1 segment right after SOI
		seg := append([]byte{0xFF, 0xE1, byte((len(exif) + 2) >> 8), byte(len(exif) + 2)}, exif...)
		b = append(append(append([]byte{}, b[:2]...), seg...), b[2:]...)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// exifOrientation builds a minimal little-endian EXIF block with one tag.
func exifOrientation(o byte) []byte {
	return []byte("Exif\x00\x00" +
		"II*\x00\x08\x00\x00\x00" + // TIFF header, IFD at 8
		"\x01\x00" + // 1 entry
		"\x12\x01\x03\x00\x01\x00\x00\x00" + string([]byte{o, 0, 0, 0}) +
		"\x00\x00\x00\x00")
}

func TestThumbResizeAndOrientation(t *testing.T) {
	dir := t.TempDir()
	s, err := New(filepath.Join(dir, "cache"), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "photo.jpg")
	writeJPEG(t, src, 2000, 1000, exifOrientation(6)) // rotate 90° CW
	fi, _ := os.Stat(src)

	p, err := s.Get(1, "/photo.jpg", src, fi, Thumb)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(p)
	cfg, err := jpeg.DecodeConfig(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 240 || cfg.Height != Thumb {
		t.Fatalf("got %dx%d, want 240x%d (rotated)", cfg.Width, cfg.Height, Thumb)
	}
	// Second call hits the cache.
	if p2, err := s.Get(1, "/photo.jpg", src, fi, Thumb); err != nil || p2 != p {
		t.Fatalf("cache miss: %v %s %s", err, p, p2)
	}
}

func TestThumbPNGAndBudget(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(filepath.Join(dir, "cache"), 1<<20) // 1 MB budget
	src := filepath.Join(dir, "big.png")
	f, _ := os.Create(src)
	png.Encode(f, image.NewNRGBA(image.Rect(0, 0, 1000, 1000))) // needs ~4 MB
	f.Close()
	fi, _ := os.Stat(src)
	if _, err := s.Get(1, "/big.png", src, fi, Thumb); err != ErrUnsupported {
		t.Fatalf("over budget: got %v, want ErrUnsupported", err)
	}

	s2, _ := New(filepath.Join(dir, "cache2"), 64<<20)
	if _, err := s2.Get(1, "/big.png", src, fi, Thumb); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "a.txt")
	os.WriteFile(txt, []byte("hi"), 0o644)
	fi, _ = os.Stat(txt)
	if _, err := s2.Get(1, "/a.txt", txt, fi, Thumb); err != ErrUnsupported {
		t.Fatalf("text file: got %v", err)
	}
}

func TestVideoPoster(t *testing.T) {
	dir := t.TempDir()
	s, _ := New(filepath.Join(dir, "cache"), 64<<20)
	vid := filepath.Join(dir, "clip.mp4")
	os.WriteFile(vid, []byte("not really a video"), 0o644)
	fi, _ := os.Stat(vid)
	if _, err := s.Get(1, "/clip.mp4", vid, fi, Thumb); err != ErrNoPoster {
		t.Fatalf("got %v, want ErrNoPoster", err)
	}
	if err := s.Store(1, "/clip.mp4", fi, bytes.NewReader([]byte("garbage"))); err == nil {
		t.Fatal("stored a non-JPEG poster")
	}
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 320, 180)), nil)
	if err := s.Store(1, "/clip.mp4", fi, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(1, "/clip.mp4", vid, fi, Thumb); err != nil {
		t.Fatal(err)
	}
}

func TestJPEGHeaderSampling(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.jpg")
	writeJPEG(t, p, 64, 48, exifOrientation(3)) // Go's encoder writes 4:2:0
	f, _ := os.Open(p)
	defer f.Close()
	o, bpp, prog := jpegHeader(f)
	if o != 3 || bpp != 1.5 || prog {
		t.Fatalf("got orientation %d, %.2f B/px; want 3, 1.50", o, bpp)
	}
}

func TestScaleShift(t *testing.T) {
	for _, c := range []struct{ w, h, box, want int }{
		{4032, 3024, Thumb, 3},   // 504 px
		{3264, 2448, Thumb, 3},   // 408 px: just 85% of 480
		{8064, 6048, Thumb, 3},   // 1008 px
		{4032, 3024, Preview, 1}, // 2016 px
		{8064, 6048, Preview, 2}, // 2016 px
		{1600, 1200, Preview, 0},
		{300, 200, Thumb, 0},
	} {
		if got := scaleShift(c.w, c.h, c.box); got != c.want {
			t.Errorf("scaleShift(%d, %d, %d) = %d, want %d", c.w, c.h, c.box, got, c.want)
		}
	}
}

func TestSizeFollowsOrientation(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		orient byte
		w, h   int
	}{{1, 64, 48}, {3, 64, 48}, {6, 48, 64}, {8, 48, 64}} {
		p := filepath.Join(dir, "a.jpg")
		writeJPEG(t, p, 64, 48, exifOrientation(c.orient))
		if w, h, err := Size(p); err != nil || w != c.w || h != c.h {
			t.Errorf("orientation %d: %dx%d, %v; want %dx%d", c.orient, w, h, err, c.w, c.h)
		}
	}
	if _, _, err := Size(filepath.Join(dir, "clip.mp4")); err != ErrUnsupported {
		t.Errorf("video: %v", err)
	}
}
