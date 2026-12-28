package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func sampleJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetRGBA(x, y, color.RGBA{uint8(x), uint8(y), uint8(x + y), 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func part(b *bytes.Buffer, j []byte, n int) {
	fmt.Fprintf(b, "--frame\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", n)
	b.Write(j)
	b.WriteString("\r\n")
}

type tinyReader struct{ r io.Reader }

func (t tinyReader) Read(b []byte) (int, error) {
	if len(b) > 7 {
		b = b[:7]
	}
	return t.r.Read(b)
}
func TestMJPEGFragmentedAndMetadata(t *testing.T) {
	a := sampleJPEG(t, 640, 1440) // Insert valid JPEG APP15 containing a fake EOI marker.
	a = append(append(append([]byte{}, a[:2]...), []byte{0xff, 0xef, 0, 6, 0xff, 0xd9, 1, 2}...), a[2:]...)
	b := sampleJPEG(t, 1440, 640)
	var raw bytes.Buffer
	part(&raw, a, len(a))
	part(&raw, b, len(b))
	raw.WriteString("--frame--\r\n")
	r, err := frameReader(tinyReader{&raw}, "multipart/x-mixed-replace; boundary=frame")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]byte{a, b} {
		f, e := readFrame(r)
		if e != nil || !bytes.Equal(f, want) {
			t.Fatalf("frame %d %v", i, e)
		}
		im, e := decodeFrame(f)
		if e != nil {
			t.Fatal(e)
		}
		pix, w, h := dibPixels(im)
		if len(pix) != w*h*4 || w*h != 640*1440 {
			t.Fatal("bad decoded size")
		}
	}
	if _, e := readFrame(r); e != io.EOF {
		t.Fatalf("expected EOF: %v", e)
	}
}
func TestMJPEGWrongLength(t *testing.T) {
	j := sampleJPEG(t, 16, 16)
	var b bytes.Buffer
	part(&b, j, len(j)+1)
	b.WriteString("--frame--\r\n")
	r, _ := frameReader(&b, "multipart/x-mixed-replace; boundary=frame")
	if _, e := readFrame(r); e == nil {
		t.Fatal("accepted incomplete frame")
	}
}
func TestMJPEGInvalidBoundaryAndOversize(t *testing.T) {
	if _, e := frameReader(bytes.NewReader(nil), "text/html"); e == nil {
		t.Fatal("accepted non-MJPEG")
	}
	var b bytes.Buffer
	part(&b, []byte{1}, maxFrameBytes+1)
	r, _ := frameReader(&b, "multipart/x-mixed-replace; boundary=frame")
	if _, e := readFrame(r); e == nil {
		t.Fatal("accepted oversized frame")
	}
}
func TestDIBColorAndOrder(t *testing.T) {
	im := image.NewRGBA(image.Rect(4, 8, 6, 10))
	im.SetRGBA(4, 8, color.RGBA{255, 0, 0, 255})
	im.SetRGBA(5, 8, color.RGBA{0, 255, 0, 255})
	im.SetRGBA(4, 9, color.RGBA{0, 0, 255, 255})
	p, w, h := dibPixels(im)
	if w != 2 || h != 2 || !bytes.Equal(p[:12], []byte{0, 0, 255, 255, 0, 255, 0, 255, 255, 0, 0, 255}) {
		t.Fatalf("bad DIB: %v", p)
	}
}

// A live sender may pause on a static screen. The first complete JPEG must be
// readable immediately, without the next MIME boundary arriving.
func TestHTTPFrameWithoutNextBoundary(t *testing.T) {
	j := sampleJPEG(t, 640, 1440)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
		var b bytes.Buffer
		part(&b, j, len(j))
		w.Write(b.Bytes())
		w.(http.Flusher).Flush()
		<-release
	}))
	defer server.Close()
	defer close(release)
	client := http.Client{Timeout: 2 * time.Second}
	res, e := client.Get(server.URL)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	r, e := frameReader(res.Body, res.Header.Get("Content-Type"))
	if e != nil {
		t.Fatal(e)
	}
	f, e := readFrame(r)
	if e != nil || !bytes.Equal(f, j) {
		t.Fatalf("first live frame blocked or corrupted: %v", e)
	}
}
