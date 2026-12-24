// Package thumbs makes and caches image thumbnails and previews.
//
// Everything is pure Go so the image stays a single static binary. Decoding a
// big photo is the expensive part (a 50 MP JPEG needs about 75 MB of RAM), so a
// weighted semaphore caps the memory all decodes in flight may use at once.
// Video posters are captured by the browser and stored here (see Store).
package thumbs

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "image/gif"
	_ "image/png"

	xdraw "golang.org/x/image/draw"

	"github.com/reapertakumi/aerovault/internal/thumbs/jpegscale"
	_ "golang.org/x/image/webp"
)

// Sizes: the longest edge of the output, in pixels.
const (
	Thumb   = 480  // grid tiles
	Preview = 2048 // full-screen viewer
)

var (
	// ErrUnsupported means no thumbnail can be made for this file (not an image
	// Go can decode, or too big to decode within the memory budget).
	ErrUnsupported = errors.New("no thumbnail for this file")
	// ErrNoPoster means no browser-captured video poster has been stored yet.
	ErrNoPoster = errors.New("no poster yet")
	// ErrLater is what Poster says when it can't take one just now.
	ErrLater = errors.New("try again later")
)

// Kind classifies a file name for the UI and for thumbnailing.
func Kind(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".avif", ".heic", ".heif":
		return "image"
	case ".mp4", ".m4v", ".mov", ".webm", ".mkv", ".ogv", ".3gp":
		return "video"
	case ".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus":
		return "audio"
	}
	return ""
}

// decodable reports whether Go can decode this image format.
func decodable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

type Service struct {
	dir string
	mem *weighted

	// one generation per output file at a time; others wait for it
	mu       sync.Mutex
	inflight map[string]*sync.WaitGroup

	cpu  chan struct{} // renders at once: one per CPU core
	busy atomic.Int32  // renders someone is waiting for (the background worker yields)
	warm *warmer

	// Poster takes a still picture (JPEG) from a video, if the server can.
	// Set it before the first request.
	Poster   func(abs string) ([]byte, error)
	posters  atomic.Int32 // being waited for
	noPoster sync.Map     // cache paths of videos it could not read
}

// New stores thumbnails under dir. memBudget is the most bytes of decoded
// pixels allowed in memory at once (images needing more are skipped).
func New(dir string, memBudget int64) (*Service, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	return &Service{
		dir: dir, mem: newWeighted(memBudget), inflight: map[string]*sync.WaitGroup{},
		cpu:  make(chan struct{}, runtime.NumCPU()),
		warm: &warmer{fresh: make(chan warmJob, 2048), backlog: make(chan warmJob, 64)},
	}, nil
}

// DeleteUser drops a user's cached thumbnails.
func (s *Service) DeleteUser(userID int64) error {
	return os.RemoveAll(filepath.Join(s.dir, strconv.FormatInt(userID, 10)))
}

// cachePath is keyed by path, size, mtime and box, so an edited or replaced
// file gets a new thumbnail and the old one is simply never read again.
func (s *Service) cachePath(userID int64, rel string, fi os.FileInfo, box int) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d", rel, fi.Size(), fi.ModTime().UnixNano(), box)))
	name := hex.EncodeToString(h[:])
	return filepath.Join(s.dir, strconv.FormatInt(userID, 10), name[:2], name+".jpg")
}

// Get returns the path of a cached JPEG for the file at abs (rel is its
// user-relative path), making it first if needed.
func (s *Service) Get(userID int64, rel, abs string, fi os.FileInfo, box int) (string, error) {
	return s.get(userID, rel, abs, fi, box, true)
}

// get is Get; waiting is false for the background worker.
func (s *Service) get(userID int64, rel, abs string, fi os.FileInfo, box int, waiting bool) (string, error) {
	if Kind(fi.Name()) == "video" {
		return s.videoPoster(s.cachePath(userID, rel, fi, 0), abs, waiting)
	}
	if !decodable(fi.Name()) {
		return "", ErrUnsupported
	}
	out := s.cachePath(userID, rel, fi, box)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}

	if waiting {
		s.busy.Add(1)
		defer s.busy.Add(-1)
	}
	s.mu.Lock()
	if wg, ok := s.inflight[out]; ok {
		s.mu.Unlock()
		wg.Wait()
		if _, err := os.Stat(out); err == nil {
			return out, nil
		}
		return "", ErrUnsupported
	}
	wg := &sync.WaitGroup{}
	wg.Add(1)
	s.inflight[out] = wg
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflight, out)
		s.mu.Unlock()
		wg.Done()
	}()

	s.cpu <- struct{}{}
	start := time.Now()
	data, err := s.render(abs, box)
	<-s.cpu
	if err != nil {
		return "", err
	}
	if d := time.Since(start); d > time.Second {
		log.Printf("thumbnail: %dpx of %s took %s", box, fi.Name(), d.Round(10*time.Millisecond))
	}
	return out, writeAtomic(out, data)
}

// videoPoster returns the picture kept for a video, or takes one from it. A
// page full of videos would wait long for that: past a few at a time the
// browser is told there is none, and makes it from the video itself.
func (s *Service) videoPoster(p, abs string, waiting bool) (string, error) {
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	if s.Poster == nil {
		return "", ErrNoPoster
	}
	if _, bad := s.noPoster.Load(p); bad {
		return "", ErrNoPoster
	}
	if waiting {
		defer s.posters.Add(-1)
		if s.posters.Add(1) > 3 {
			return "", ErrNoPoster
		}
	}
	b, err := s.Poster(abs)
	if _, serr := os.Stat(p); serr == nil {
		return p, nil // the browser was quicker
	}
	if errors.Is(err, ErrLater) {
		return "", fmt.Errorf("%w: %w", ErrNoPoster, ErrLater)
	}
	if err != nil {
		s.noPoster.Store(p, true)
		return "", ErrNoPoster
	}
	return p, writeAtomic(p, b)
}

// Size reads how big a picture is, the way it is shown (turned by its EXIF
// orientation). Only the header is read, so it is quick for any file.
func Size(abs string) (w, h int, err error) {
	if !decodable(abs) {
		return 0, 0, ErrUnsupported
	}
	f, err := os.Open(abs)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, ErrUnsupported
	}
	if format == "jpeg" {
		if orient, _, _ := jpegHeader(f); orient >= 5 { // on its side
			return cfg.Height, cfg.Width, nil
		}
	}
	return cfg.Width, cfg.Height, nil
}

// Store saves a browser-captured JPEG poster for a video.
func (s *Service) Store(userID int64, rel string, fi os.FileInfo, r io.Reader) error {
	if Kind(fi.Name()) != "video" {
		return ErrUnsupported
	}
	b, err := io.ReadAll(io.LimitReader(r, 1<<20+1))
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return errors.New("poster too large")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width > Preview || cfg.Height > Preview || cfg.Width == 0 || cfg.Height == 0 {
		return errors.New("poster must be a JPEG up to 2048 px")
	}
	return writeAtomic(s.cachePath(userID, rel, fi, 0), b)
}

// render decodes, scales and JPEG-encodes abs. Everything that needs big
// buffers happens while its share of the memory budget is held.
func (s *Service) render(abs string, box int) ([]byte, error) {
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil {
		return nil, ErrUnsupported
	}
	// Estimate decoded size: JPEG is YCbCr (1.5 B/px for the usual 4:2:0,
	// 3 B/px for 4:4:4), the others decode to 4 B/px.
	px := int64(cfg.Width) * int64(cfg.Height)
	need := px * 4
	orient, shift := 1, 0
	dw, dh := cfg.Width, cfg.Height // decoded size
	if format == "jpeg" {
		// JPEGs are decoded straight at 1/2, 1/4 or 1/8 of the size when
		// that still leaves enough pixels for box.
		var bpp float64
		var progressive bool
		orient, bpp, progressive = jpegHeader(f)
		shift = scaleShift(cfg.Width, cfg.Height, box)
		dw, dh = (cfg.Width+(1<<shift)-1)>>shift, (cfg.Height+(1<<shift)-1)>>shift
		need = int64(float64(dw)*float64(dh)*bpp*1.05) + 1<<20
		if progressive {
			// every coefficient of the whole picture is kept between scans
			need += int64(float64(px) * bpp * 4)
		}
	}
	if format == "gif" {
		need = px * 2 // first frame paletted + composite
	}
	// Plus the scaled copy, a rotated copy (if the photo needs turning), the
	// box-averaged intermediate and the JPEG output.
	ow, oh := fit(cfg.Width, cfg.Height, box)
	out := int64(ow) * int64(oh) * 4
	need += out + out/4
	if orient > 1 {
		need += out
	}
	if k := min(dw/max(ow, 1), dh/max(oh, 1)); k >= 2 {
		need += int64(dw/k) * int64(dh/k) * 4
	}
	if px == 0 || !s.mem.acquire(need) {
		return nil, ErrUnsupported
	}
	defer s.mem.release(need)
	if need > 16<<20 {
		// Hand the big pixel buffer back to the OS straight away instead of
		// letting the heap grow to 2x before the next GC: keeps the Pi's
		// RSS close to one decode at a time.
		defer debug.FreeOSMemory()
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var src image.Image
	if format == "jpeg" {
		src, err = jpegscale.DecodeScaled(bufio.NewReaderSize(f, 64<<10), shift)
	} else {
		src, _, err = image.Decode(f)
	}
	if err != nil {
		return nil, ErrUnsupported
	}
	small := resize(src, box)
	src = nil
	var buf bytes.Buffer
	buf.Grow(int(out / 8))
	if err := jpeg.Encode(&buf, orientate(small, orient), &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// scaleShift picks the smallest JPEG decode size (1/1 to 1/8) whose longest
// edge is still at least 85% of box: a 12 MP photo (4032 px) decodes at 1/8
// (504 px) for a 480 px thumbnail and at 1/2 (2016 px) for a 2048 px preview.
func scaleShift(w, h, box int) int {
	long := max(w, h)
	shift := 0
	for shift < 3 && (long>>(shift+1))*100 >= box*85 {
		shift++
	}
	return shift
}

// fit returns w x h scaled so the longest edge is at most box.
func fit(w, h, box int) (int, int) {
	if w <= box && h <= box {
		return w, h
	}
	if w >= h {
		return box, max(1, h*box/w)
	}
	return max(1, w*box/h), box
}

// resize scales img so its longest edge is at most box, keeping the aspect
// ratio, and flattens any transparency onto a dark background (JPEG output).
func resize(img image.Image, box int) *image.RGBA {
	b := img.Bounds()
	w, h := fit(b.Dx(), b.Dy(), box)
	// Box-average down to between 1x and 2x the target (fast, no aliasing,
	// tiny memory), then bilinear for the last step. Kernel scalers such as
	// CatmullRom are avoided on purpose: they allocate dstW*srcH*32 bytes of
	// scratch, which is hundreds of MB for a phone photo.
	if k := min(b.Dx()/w, b.Dy()/h); k >= 2 {
		switch src := img.(type) {
		case *image.YCbCr:
			img = shrinkYCbCr(src, k)
		case *image.RGBA:
			img = shrinkPix(src.Pix, src.Stride, b, k, false)
		case *image.NRGBA:
			img = shrinkPix(src.Pix, src.Stride, b, k, true)
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{color.RGBA{0x1a, 0x1d, 0x24, 0xff}}, image.Point{}, draw.Src)
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
	return dst
}

// shrinkPix averages k x k blocks of a 4-bytes-per-pixel image.
func shrinkPix(pix []byte, stride int, b image.Rectangle, k int, straight bool) image.Image {
	w, h := b.Dx()/k, b.Dy()/k
	var out []byte
	var res image.Image
	if straight {
		d := image.NewNRGBA(image.Rect(0, 0, w, h))
		out, res = d.Pix, d
	} else {
		d := image.NewRGBA(image.Rect(0, 0, w, h))
		out, res = d.Pix, d
	}
	n := uint32(k * k)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum [4]uint32
			for dy := 0; dy < k; dy++ {
				row := (y*k+dy)*stride + x*k*4
				for dx := 0; dx < k*4; dx += 4 {
					sum[0] += uint32(pix[row+dx])
					sum[1] += uint32(pix[row+dx+1])
					sum[2] += uint32(pix[row+dx+2])
					sum[3] += uint32(pix[row+dx+3])
				}
			}
			i := (y*w + x) * 4
			out[i], out[i+1], out[i+2], out[i+3] = uint8(sum[0]/n), uint8(sum[1]/n), uint8(sum[2]/n), uint8(sum[3]/n)
		}
	}
	return res
}

// shrinkYCbCr averages k x k blocks of a YCbCr image into an RGBA image.
func shrinkYCbCr(src *image.YCbCr, k int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()/k, b.Dy()/k
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	n := uint32(k * k)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var ys, cbs, crs uint32
			for dy := 0; dy < k; dy++ {
				sy := b.Min.Y + y*k + dy
				for dx := 0; dx < k; dx++ {
					sx := b.Min.X + x*k + dx
					ys += uint32(src.Y[src.YOffset(sx, sy)])
					ci := src.COffset(sx, sy)
					cbs += uint32(src.Cb[ci])
					crs += uint32(src.Cr[ci])
				}
			}
			r, g, bl := color.YCbCrToRGB(uint8(ys/n), uint8(cbs/n), uint8(crs/n))
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = r, g, bl, 0xff
		}
	}
	return dst
}

// orientate applies an EXIF orientation (1-8) to a small image.
func orientate(src *image.RGBA, o int) image.Image {
	if o < 2 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			si, di := src.PixOffset(x, y), dst.PixOffset(nx, ny)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}

// jpegHeader reads the EXIF orientation (1 if none), the decoded bytes per
// pixel implied by the chroma subsampling (3 if unknown) and whether it is
// progressive from a JPEG.
func jpegHeader(r io.ReadSeeker) (orient int, bpp float64, progressive bool) {
	orient, bpp = 1, 3
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return
	}
	head := make([]byte, 128<<10) // EXIF and SOF live near the start
	n, _ := io.ReadFull(r, head)
	head = head[:n]
	if len(head) < 4 || head[0] != 0xFF || head[1] != 0xD8 {
		return
	}
	for i := 2; i+4 <= len(head); {
		if head[i] != 0xFF {
			return
		}
		marker := head[i+1]
		size := int(head[i+2])<<8 | int(head[i+3])
		if marker == 0xDA || size < 2 { // start of scan: no more headers
			return
		}
		seg := head[i+4 : min(len(head), i+2+size)]
		switch {
		case marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00":
			orient = tiffOrientation(seg[6:])
		case (marker == 0xC0 || marker == 0xC1 || marker == 0xC2) && len(seg) >= 6:
			// SOF: precision, height, width, ncomp, then (id, HxV, table) each
			progressive = marker == 0xC2
			nc := int(seg[5])
			if len(seg) >= 6+3*nc && nc > 0 {
				hmax, vmax := 1, 1
				for c := 0; c < nc; c++ {
					f := seg[6+3*c+1]
					hmax, vmax = max(hmax, int(f>>4)), max(vmax, int(f&15))
				}
				sum := 0.0
				for c := 0; c < nc; c++ {
					f := seg[6+3*c+1]
					sum += float64(int(f>>4)*int(f&15)) / float64(hmax*vmax)
				}
				bpp = sum
			}
		}
		i += 2 + size
	}
	return
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var u16 func([]byte) int
	var u32 func([]byte) int
	switch string(t[:2]) {
	case "II":
		u16 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 }
		u32 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24 }
	case "MM":
		u16 = func(b []byte) int { return int(b[1]) | int(b[0])<<8 }
		u32 = func(b []byte) int { return int(b[3]) | int(b[2])<<8 | int(b[1])<<16 | int(b[0])<<24 }
	default:
		return 1
	}
	ifd := u32(t[4:8])
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	n := u16(t[ifd:])
	for i := 0; i < n; i++ {
		e := ifd + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if u16(t[e:]) == 0x0112 {
			if v := u16(t[e+8:]); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// weighted is a tiny weighted semaphore. acquire fails at once for a request
// bigger than the whole budget, and otherwise waits for room.
type weighted struct {
	mu   sync.Mutex
	cond *sync.Cond
	size int64
	used int64
}

func newWeighted(n int64) *weighted {
	w := &weighted{size: n}
	w.cond = sync.NewCond(&w.mu)
	return w
}

func (w *weighted) acquire(n int64) bool {
	if n > w.size {
		return false
	}
	w.mu.Lock()
	for w.used+n > w.size {
		w.cond.Wait()
	}
	w.used += n
	w.mu.Unlock()
	return true
}

func (w *weighted) release(n int64) {
	w.mu.Lock()
	w.used -= n
	w.mu.Unlock()
	w.cond.Broadcast()
}
