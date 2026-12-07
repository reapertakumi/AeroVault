package jpegscale

import "math"

// The reduced inverse DCT gives, for each k x k group of pixels of an 8x8
// block, the exact average of what the full inverse DCT would give there.
// Averaging is linear, so out = A * F * Aᵀ with
//
//	A[i][u] = 1/k * sum over x in group i of C(u)/2 * cos((2x+1)uπ/16)
//
// (C(0) = 1/√2, else 1), computed in fixed point.
const redBits = 13

var redA [4][8][8]int64 // [shift][output index][frequency]

func init() {
	for shift := 1; shift <= 2; shift++ {
		k := 1 << shift
		for i := 0; i < 8/k; i++ {
			for u := 0; u < 8; u++ {
				cu := 1.0
				if u == 0 {
					cu = 1 / math.Sqrt2
				}
				var sum float64
				for x := i * k; x < (i+1)*k; x++ {
					sum += cu / 2 * math.Cos(float64(2*x+1)*float64(u)*math.Pi/16)
				}
				redA[shift][i][u] = int64(math.Round(sum / float64(k) * (1 << redBits)))
			}
		}
	}
}

// reducedIDCT writes the (8>>shift)² averaged pixels of the dequantized
// block b (natural order, row = vertical frequency) to dst.
func reducedIDCT(b *block, shift int, dst []byte, stride int) {
	n := 8 >> shift
	a := &redA[shift]
	var tmp [4][8]int64 // tmp[row][u] = sum over v of A[row][v] * F[v][u]
	for v := 0; v < 8; v++ {
		row := b[v*8 : v*8+8]
		if row[0]|row[1]|row[2]|row[3]|row[4]|row[5]|row[6]|row[7] == 0 {
			continue // most high-frequency rows are empty
		}
		for r := 0; r < n; r++ {
			av := a[r][v]
			for u := 0; u < 8; u++ {
				tmp[r][u] += av * int64(row[u])
			}
		}
	}
	const half = 1 << (2*redBits - 1)
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			var sum int64
			for u := 0; u < 8; u++ {
				sum += tmp[r][u] * a[c][u]
			}
			v := (sum+half)>>(2*redBits) + 128
			dst[r*stride+c] = uint8(min(max(v, 0), 255))
		}
	}
}
