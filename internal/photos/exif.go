// Package photos keeps albums and where photos were taken.
package photos

import (
	"encoding/binary"
	"io"
	"math"
	"os"
	"time"
)

// Place is where and when a photo was taken, from its EXIF data.
type Place struct {
	Lat, Lon float64
	Taken    int64 // unix seconds, 0 if unknown
	HasGPS   bool
}

// ReadPlace reads GPS position and capture time from a JPEG's EXIF block.
func ReadPlace(path string) (Place, error) {
	f, err := os.Open(path)
	if err != nil {
		return Place{}, err
	}
	defer f.Close()
	head := make([]byte, 128<<10)
	n, _ := io.ReadFull(f, head)
	return parseJPEG(head[:n]), nil
}

func parseJPEG(b []byte) Place {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return Place{}
	}
	for i := 2; i+4 <= len(b); {
		if b[i] != 0xFF {
			return Place{}
		}
		marker := b[i+1]
		size := int(b[i+2])<<8 | int(b[i+3])
		if marker == 0xDA || size < 2 {
			return Place{}
		}
		end := min(len(b), i+2+size)
		seg := b[i+4 : end]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return parseTIFF(seg[6:])
		}
		i += 2 + size
	}
	return Place{}
}

type tiff struct {
	b  []byte
	bo binary.ByteOrder
}

func (t tiff) u16(o int) int {
	if o < 0 || o+2 > len(t.b) {
		return 0
	}
	return int(t.bo.Uint16(t.b[o:]))
}

func (t tiff) u32(o int) int {
	if o < 0 || o+4 > len(t.b) {
		return 0
	}
	return int(t.bo.Uint32(t.b[o:]))
}

// entries returns tag -> offset of the 12-byte entry in an IFD.
func (t tiff) entries(ifd int) map[int]int {
	m := map[int]int{}
	if ifd < 8 || ifd+2 > len(t.b) {
		return m
	}
	n := t.u16(ifd)
	for i := 0; i < n && i < 500; i++ {
		e := ifd + 2 + i*12
		if e+12 > len(t.b) {
			break
		}
		m[t.u16(e)] = e
	}
	return m
}

// rationals reads count unsigned rationals of an entry.
func (t tiff) rationals(e, count int) []float64 {
	if t.u16(e+2) != 5 || t.u32(e+4) < count {
		return nil
	}
	off := t.u32(e + 8)
	out := make([]float64, count)
	for i := range out {
		num, den := t.u32(off+8*i), t.u32(off+8*i+4)
		if den == 0 {
			return nil
		}
		out[i] = float64(num) / float64(den)
	}
	return out
}

func (t tiff) ascii(e int) string {
	n := t.u32(e + 4)
	off := e + 8
	if n > 4 {
		off = t.u32(e + 8)
	}
	if n <= 0 || off < 0 || off+n > len(t.b) {
		return ""
	}
	s := t.b[off : off+n]
	for len(s) > 0 && s[len(s)-1] == 0 {
		s = s[:len(s)-1]
	}
	return string(s)
}

func parseTIFF(b []byte) Place {
	var p Place
	if len(b) < 8 {
		return p
	}
	t := tiff{b: b}
	switch string(b[:2]) {
	case "II":
		t.bo = binary.LittleEndian
	case "MM":
		t.bo = binary.BigEndian
	default:
		return p
	}
	ifd0 := t.entries(t.u32(4))
	if e, ok := ifd0[0x8769]; ok { // Exif sub-IFD: DateTimeOriginal
		sub := t.entries(t.u32(e + 8))
		for _, tag := range []int{0x9003, 0x9004} {
			if d, ok := sub[tag]; ok {
				if tm, err := time.ParseInLocation("2006:01:02 15:04:05", t.ascii(d), time.Local); err == nil {
					p.Taken = tm.Unix()
					break
				}
			}
		}
	}
	if p.Taken == 0 {
		if d, ok := ifd0[0x0132]; ok {
			if tm, err := time.ParseInLocation("2006:01:02 15:04:05", t.ascii(d), time.Local); err == nil {
				p.Taken = tm.Unix()
			}
		}
	}
	e, ok := ifd0[0x8825] // GPS IFD
	if !ok {
		return p
	}
	g := t.entries(t.u32(e + 8))
	latRef, lonRef := g[0x0001], g[0x0003]
	lat, lon := t.rationals(g[0x0002], 3), t.rationals(g[0x0004], 3)
	if lat == nil || lon == nil || latRef == 0 || lonRef == 0 {
		return p
	}
	p.Lat = lat[0] + lat[1]/60 + lat[2]/3600
	p.Lon = lon[0] + lon[1]/60 + lon[2]/3600
	if t.ascii(latRef) == "S" || (t.u32(latRef+4) <= 4 && b[latRef+8] == 'S') {
		p.Lat = -p.Lat
	}
	if t.ascii(lonRef) == "W" || (t.u32(lonRef+4) <= 4 && b[lonRef+8] == 'W') {
		p.Lon = -p.Lon
	}
	// 0,0 is what cameras without a fix write
	if math.Abs(p.Lat) > 90 || math.Abs(p.Lon) > 180 || (p.Lat == 0 && p.Lon == 0) || math.IsNaN(p.Lat) || math.IsNaN(p.Lon) {
		return Place{Taken: p.Taken}
	}
	p.HasGPS = true
	return p
}
