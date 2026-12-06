package main

import "encoding/binary"

type rect struct{ L, T, R, B int32 }

const (
	inputKeyboard = iota
	inputRelative
	inputTouch
)

// A single-contact touchscreen (Digitizers / Touch Screen), with a tip switch,
// in-range flag, and absolute unsigned 15-bit X/Y coordinates in 16-bit fields.
// Device firmware decides whether the external HID is mapped to its display.
const touchDescriptor = "050D0904A1010922A1020942093215002501750195028102750695018103050109300931150026FF7F751095028102C0C0"

// Fit the image exactly as the renderer does, including letterboxing.
func imageRect(v rect, fw, fh int) rect {
	w, h := int(v.R-v.L), int(v.B-v.T)
	if w <= 0 || h <= 0 || fw <= 0 || fh <= 0 {
		return rect{}
	}
	if int64(w)*int64(fh) > int64(h)*int64(fw) {
		w = h * fw / fh
	} else {
		h = w * fh / fw
	}
	if w <= 0 || h <= 0 {
		return rect{}
	}
	x, y := v.L+(v.R-v.L-int32(w))/2, v.T+(v.B-v.T-int32(h))/2
	return rect{x, y, x + int32(w), y + int32(h)}
}
func contains(r rect, x, y int) bool {
	return x >= int(r.L) && x < int(r.R) && y >= int(r.T) && y < int(r.B)
}
func touchCoords(r rect, x, y int, clampOutside bool) (uint16, uint16, bool) {
	w, h := int(r.R-r.L), int(r.B-r.T)
	if w < 2 || h < 2 || (!clampOutside && !contains(r, x, y)) {
		return 0, 0, false
	}
	x -= int(r.L)
	y -= int(r.T)
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x >= w {
		x = w - 1
	}
	if y >= h {
		y = h - 1
	}
	return uint16(int64(x) * 32767 / int64(w-1)), uint16(int64(y) * 32767 / int64(h-1)), true
}
func touchReport(x, y uint16, down bool) []byte {
	b := make([]byte, 5)
	if down {
		b[0] = 3
	}
	binary.LittleEndian.PutUint16(b[1:3], x)
	binary.LittleEndian.PutUint16(b[3:5], y)
	return b
}
