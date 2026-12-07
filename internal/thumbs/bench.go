package thumbs

import (
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"
)

// Bench times thumbnail and preview generation for typical phone photos on
// this machine (`aerovault bench`), so the speed can be checked on the Pi.
func Bench(dir string, w io.Writer) error {
	work, err := os.MkdirTemp(dir, "bench-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	fmt.Fprintf(w, "AeroVault thumbnail benchmark (%s/%s, %d CPUs)\n\n", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	fmt.Fprintf(w, "%-22s %10s %10s %12s\n", "photo", "thumb", "preview", "peak memory")
	for _, c := range []struct {
		name string
		w, h int
	}{{"12 MP (4032x3024)", 4032, 3024}, {"48 MP (8064x6048)", 8064, 6048}} {
		src := filepath.Join(work, "photo.jpg")
		if err := writeTestJPEG(src, c.w, c.h); err != nil {
			return err
		}
		fi, err := os.Stat(src)
		if err != nil {
			return err
		}
		s, err := New(filepath.Join(work, "cache"), 96<<20)
		if err != nil {
			return err
		}
		debug.FreeOSMemory()
		var times [2]time.Duration
		peak := uint64(0)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() { // sample the heap while working
			defer close(done)
			var m runtime.MemStats
			for {
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapInuse)
				select {
				case <-stop:
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()
		for i, box := range []int{Thumb, Preview} {
			t := time.Now()
			if _, err := s.Get(1, "/photo.jpg", src, fi, box); err != nil {
				close(stop)
				<-done
				return fmt.Errorf("%s: %w", c.name, err)
			}
			times[i] = time.Since(t)
		}
		close(stop)
		<-done
		fmt.Fprintf(w, "%-22s %9.2fs %9.2fs %9d MB\n", c.name, times[0].Seconds(), times[1].Seconds(), peak>>20)
		os.RemoveAll(filepath.Join(work, "cache"))
	}
	fmt.Fprintln(w, "\nEach thumbnail is made once, the first time it is shown, then served from the cache.")
	return nil
}

// writeTestJPEG writes a 4:2:0 JPEG with some detail, like a camera photo.
func writeTestJPEG(path string, w, h int) error {
	img := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Y[y*img.YStride+x] = uint8((x ^ y) + x*y/97)
		}
	}
	for i := range img.Cb {
		img.Cb[i], img.Cr[i] = uint8(i/7), uint8(i/13)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 85}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
