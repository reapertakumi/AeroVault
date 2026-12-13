package photos

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// gpsJPEG builds a JPEG header with an EXIF block holding a GPS position.
func gpsJPEG(lat, lon float64, latRef, lonRef byte, date string) []byte {
	var t bytes.Buffer
	be := binary.BigEndian
	w16 := func(v int) { binary.Write(&t, be, uint16(v)) }
	w32 := func(v int) { binary.Write(&t, be, uint32(v)) }
	t.WriteString("MM")
	w16(42)
	w32(8)
	// IFD0 at 8: 2 entries (DateTime, GPS pointer)
	w16(2)
	dateOff := 8 + 2 + 2*12 + 4
	gpsOff := dateOff + 20
	w16(0x0132)
	w16(2)
	w32(20)
	w32(dateOff)
	w16(0x8825)
	w16(4)
	w32(1)
	w32(gpsOff)
	w32(0)
	d := make([]byte, 20)
	copy(d, date)
	t.Write(d)
	// GPS IFD: 4 entries
	ratOff := gpsOff + 2 + 4*12 + 4
	w16(4)
	w16(1)
	w16(2)
	w32(2)
	t.Write([]byte{latRef, 0, 0, 0})
	w16(2)
	w16(5)
	w32(3)
	w32(ratOff)
	w16(3)
	w16(2)
	w32(2)
	t.Write([]byte{lonRef, 0, 0, 0})
	w16(4)
	w16(5)
	w32(3)
	w32(ratOff + 24)
	w32(0)
	dms := func(v float64) {
		deg := math.Floor(v)
		min := math.Floor((v - deg) * 60)
		sec := ((v-deg)*60 - min) * 60
		w32(int(deg))
		w32(1)
		w32(int(min))
		w32(1)
		w32(int(sec * 1000))
		w32(1000)
	}
	dms(lat)
	dms(lon)
	seg := append([]byte("Exif\x00\x00"), t.Bytes()...)
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1, byte((len(seg) + 2) >> 8), byte(len(seg) + 2)}
	out = append(out, seg...)
	return append(out, 0xFF, 0xDA, 0, 2)
}

func TestReadGPS(t *testing.T) {
	p := parseJPEG(gpsJPEG(48.8584, 2.2945, 'N', 'E', "2025:07:14 10:30:00"))
	if !p.HasGPS || math.Abs(p.Lat-48.8584) > 1e-4 || math.Abs(p.Lon-2.2945) > 1e-4 || p.Taken == 0 {
		t.Fatalf("got %+v", p)
	}
	p = parseJPEG(gpsJPEG(33.8688, 151.2093, 'S', 'W', ""))
	if !p.HasGPS || p.Lat > -33 || p.Lon > -151 {
		t.Fatalf("south/west: %+v", p)
	}
	if p := parseJPEG(gpsJPEG(0, 0, 'N', 'E', "")); p.HasGPS {
		t.Fatal("0,0 taken as a place")
	}
	if p := parseJPEG([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0, 10, 'E', 'x', 'i', 'f', 0, 0, 'M', 'M'}); p.HasGPS {
		t.Fatal("garbage")
	}
}
