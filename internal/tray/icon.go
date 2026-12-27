package tray

import "tungsten/internal/instance"

// The element tile uses an original angular W and the atomic number 74.
// Samples are rendered into premultiplied BGRA for Windows icons.
var wShape = [][2]float64{{2, 5}, {6, 5}, {8.2, 16}, {11, 7}, {14, 7}, {16.8, 16}, {19, 5}, {23, 5}, {18.9, 20}, {14.9, 20}, {12.5, 11}, {10, 20}, {6, 20}}
var digits = [2][5]string{
	{"111", "001", "010", "010", "010"},
	{"101", "101", "111", "001", "001"},
}

func insideW(x, y float64) bool {
	y = (y - 5) / 0.75
	inside := false
	for i, j := 0, len(wShape)-1; i < len(wShape); j, i = i, i+1 {
		a, b := wShape[i], wShape[j]
		if (a[1] > y) != (b[1] > y) && x < (b[0]-a[0])*(y-a[1])/(b[1]-a[1])+a[0] {
			inside = !inside
		}
	}
	return inside
}

func rounded(x, y, lo, hi, r float64) bool {
	if x < lo || y < lo || x > hi || y > hi {
		return false
	}
	cx, cy := x, y
	if cx < lo+r {
		cx = lo + r
	} else if cx > hi-r {
		cx = hi - r
	}
	if cy < lo+r {
		cy = lo + r
	} else if cy > hi-r {
		cy = hi - r
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

func iconColor(x, y float64) (r, g, b byte, ok bool) {
	if !rounded(x, y, 1, 23, 3) {
		return 0, 0, 0, false
	}
	accent := !rounded(x, y, 1.8, 22.2, 2.2) || insideW(x, y)
	for d := 0; d < 2; d++ {
		dx, dy := (x-(3.2+float64(d)*3.2))/0.8, (y-2.6)/0.8
		if dx >= 0 && dx < 3 && dy >= 0 && dy < 5 && digits[d][int(dy)][int(dx)] == '1' {
			accent = true
		}
	}
	if accent {
		if instance.Dev {
			return 255, 171, 67, true
		}
		return 86, 197, 255, true
	}
	return 34, 39, 39, true
}

// IconPixels returns the premultiplied BGRA pixels used by the native icon.
// The resource generator uses the same artwork for executable icons.
func IconPixels(size int) []byte {
	if size < 16 || size > 256 {
		return nil
	}
	out := make([]byte, size*size*4)
	const samples = 4
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var red, green, blue, count int
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					r, g, b, ok := iconColor((float64(x)+(float64(sx)+0.5)/samples)*24/float64(size),
						(float64(y)+(float64(sy)+0.5)/samples)*24/float64(size))
					if ok {
						red += int(r)
						green += int(g)
						blue += int(b)
						count++
					}
				}
			}
			i := (y*size + x) * 4
			out[i], out[i+1], out[i+2], out[i+3] = byte(blue/16), byte(green/16), byte(red/16), byte(count*255/16)
		}
	}
	return out
}
