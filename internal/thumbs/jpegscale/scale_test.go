package jpegscale

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"math/rand"
	"testing"
)

// photoLike is a smooth gradient with some noise and edges, like a photo.
func photoLike(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(x * 255 / w)
			if (x/37+y/53)%2 == 0 {
				v = 255 - v
			}
			n := uint8(r.Intn(12))
			img.Set(x, y, color.RGBA{v + n, uint8(y * 255 / h), uint8((x + y) % 256), 255})
		}
	}
	return img
}

// luma is the Y (or gray) value of a decoded pixel.
func luma(img image.Image, x, y int) float64 {
	switch m := img.(type) {
	case *image.YCbCr:
		return float64(m.Y[m.YOffset(x, y)])
	case *image.Gray:
		return float64(m.Pix[m.PixOffset(x, y)])
	}
	panic("unexpected image type")
}

// psnr compares a scaled decode with the full decode averaged down, on
// luma (chroma is subsampled differently, so it is not comparable pixel by
// pixel).
func psnr(t *testing.T, full, small image.Image, k int) float64 {
	b := small.Bounds()
	var se float64
	n := 0
	for y := 0; y < b.Dy()-1; y++ {
		for x := 0; x < b.Dx()-1; x++ {
			var sum float64
			for yy := 0; yy < k; yy++ {
				for xx := 0; xx < k; xx++ {
					sum += luma(full, x*k+xx, y*k+yy)
				}
			}
			d := sum/float64(k*k) - luma(small, x, y)
			se += d * d
			n++
		}
	}
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255/(se/float64(n)))
}

func TestDecodeScaled(t *testing.T) {
	for _, c := range []struct {
		name string
		w, h int
		gray bool
		opts *jpeg.Options
	}{
		{"420 odd size", 1001, 757, false, &jpeg.Options{Quality: 90}},
		{"gray", 640, 480, true, &jpeg.Options{Quality: 85}},
	} {
		var src image.Image = photoLike(c.w, c.h)
		if c.gray {
			g := image.NewGray(src.Bounds())
			for y := 0; y < c.h; y++ {
				for x := 0; x < c.w; x++ {
					g.Set(x, y, src.At(x, y))
				}
			}
			src = g
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, c.opts); err != nil {
			t.Fatal(err)
		}
		full, err := jpeg.Decode(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		for shift := 0; shift <= 3; shift++ {
			img, err := DecodeScaled(bytes.NewReader(buf.Bytes()), shift)
			if err != nil {
				t.Fatalf("%s shift %d: %v", c.name, shift, err)
			}
			k := 1 << shift
			if b := img.Bounds(); b.Dx() != (c.w+k-1)/k || b.Dy() != (c.h+k-1)/k {
				t.Fatalf("%s shift %d: size %v", c.name, shift, b)
			}
			p := psnr(t, full, img, k)
			min := 40.0
			if shift == 0 {
				min = 99 // identical to image/jpeg
			}
			if p < min {
				t.Errorf("%s shift %d: PSNR %.1f dB against the averaged full decode, want >= %.0f", c.name, shift, p, min)
			}
			t.Logf("%s 1/%d: %v, PSNR %.1f dB", c.name, k, img.Bounds().Size(), p)
		}
	}
}

func BenchmarkScaled(b *testing.B) {
	var buf bytes.Buffer
	jpeg.Encode(&buf, photoLike(4032, 3024), &jpeg.Options{Quality: 90})
	b.Run("image/jpeg", func(b *testing.B) {
		for range b.N {
			jpeg.Decode(bytes.NewReader(buf.Bytes()))
		}
	})
	for _, s := range []int{1, 2, 3} {
		b.Run("1/"+string(rune('0'+(1<<s))), func(b *testing.B) {
			for range b.N {
				DecodeScaled(bytes.NewReader(buf.Bytes()), s)
			}
		})
	}
}
