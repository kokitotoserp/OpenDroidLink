package main

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestTouchCoords(t *testing.T) {
	v := rect{100, 80, 500, 880}
	fit := imageRect(v, 400, 1000)
	if fit != (rect{140, 80, 460, 880}) {
		t.Fatalf("wrong fit: %+v", fit)
	}
	if _, _, ok := touchCoords(fit, 139, 80, false); ok {
		t.Fatal("letterbox accepted")
	}
	x, y, ok := touchCoords(fit, 140, 80, false)
	if !ok || x != 0 || y != 0 {
		t.Fatalf("top left: %v %v %v", x, y, ok)
	}
	x, y, ok = touchCoords(fit, 459, 879, false)
	if !ok || x != 32767 || y != 32767 {
		t.Fatalf("bottom right: %v %v %v", x, y, ok)
	}
	x, y, ok = touchCoords(fit, 999, 999, true)
	if !ok || x != 32767 || y != 32767 {
		t.Fatal("drag clipping failed")
	}
	x, y, ok = touchCoords(rect{0, 0, 0, 0}, 0, 0, false)
	if ok {
		t.Fatal("empty image accepted")
	}
}
func TestLandscapeAndMove(t *testing.T) {
	a := imageRect(rect{0, 0, 400, 800}, 1000, 500)
	b := imageRect(rect{500, 50, 900, 850}, 1000, 500)
	if a != (rect{0, 300, 400, 500}) || b != (rect{500, 350, 900, 550}) {
		t.Fatalf("landscape fit %v %v", a, b)
	}
	x, y, _ := touchCoords(a, 200, 400, false)
	xx, yy, _ := touchCoords(b, 700, 450, false)
	if x != xx || y != yy {
		t.Fatal("position affected normalized coordinates")
	}
}
func TestTouchReport(t *testing.T) {
	if !bytes.Equal(touchReport(0x1234, 0x7fff, true), []byte{3, 0x34, 0x12, 0xff, 0x7f}) {
		t.Fatal("invalid press report")
	}
	if !bytes.Equal(touchReport(0x1234, 0x7fff, false), []byte{0, 0x34, 0x12, 0xff, 0x7f}) {
		t.Fatal("invalid release report")
	}
	if _, err := hex.DecodeString(touchDescriptor); err != nil {
		t.Fatal(err)
	}
}
