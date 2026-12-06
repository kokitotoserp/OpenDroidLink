// MIT licensed. Windows native UI, local screen viewer and AOA HID input.
package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	u            = syscall.NewLazyDLL("user32.dll")
	g            = syscall.NewLazyDLL("gdi32.dll")
	k            = syscall.NewLazyDLL("kernel32.dll")
	wnd          uintptr
	edits        [3]uintptr
	buttons      [8]uintptr
	status       uintptr
	inst         uintptr
	mu           sync.Mutex
	pixels       []byte
	iw, ih       int
	videoStop    chan struct{}
	device       *USB
	keyset       = map[byte]bool{}
	mods         byte
	mouseButtons byte
	lastX, lastY int
	mouseDown    bool
	busy         bool
	pasting      bool
	cancelPaste  bool
	mouseEnabled bool
	tracking     bool
	statusMu     sync.Mutex
	statusText   string
)

func call(d *syscall.LazyDLL, n string, a ...uintptr) uintptr {
	r, _, _ := d.NewProc(n).Call(a...)
	return r
}
func s(v string) uintptr { p, _ := syscall.UTF16PtrFromString(v); return uintptr(unsafe.Pointer(p)) }
func p(v any) uintptr {
	switch x := v.(type) {
	case *rect:
		return uintptr(unsafe.Pointer(x))
	case *paint:
		return uintptr(unsafe.Pointer(x))
	case *wc:
		return uintptr(unsafe.Pointer(x))
	case *msg:
		return uintptr(unsafe.Pointer(x))
	case *bitmap:
		return uintptr(unsafe.Pointer(x))
	}
	panic("pointer")
}

type rect struct{ L, T, R, B int32 }
type point struct{ X, Y int32 }
type msg struct {
	H       uintptr
	M       uint32
	W, L    uintptr
	T       uint32
	P       point
	Private uint32
}
type paint struct {
	DC           uintptr
	Erase        int32
	R            rect
	Restore, Inc int32
	Reserved     [32]byte
}
type wc struct {
	Style                                  uint32
	Proc                                   uintptr
	Cls, Wnd                               int32
	Instance, Icon, Cursor, Bg, Menu, Name uintptr
}
type bitmap struct {
	Size                   uint32
	Width, Height          int32
	Planes, Bits           uint16
	Compression, ImageSize uint32
	X, Y                   int32
	Used, Important        uint32
}

func setStatus(t string) {
	statusMu.Lock()
	statusText = t
	statusMu.Unlock()
	call(u, "PostMessageW", wnd, 0x8001, 0, 0)
}
func text(h uintptr) string {
	n := call(u, "GetWindowTextLengthW", h)
	b := make([]uint16, n+1)
	call(u, "GetWindowTextW", h, uintptr(unsafe.Pointer(&b[0])), n+1)
	return syscall.UTF16ToString(b)
}
func control(class, title string, style uintptr, x, y, w, h, id int) uintptr {
	a := call(u, "CreateWindowExW", 0, s(class), s(title), 0x50000000|style, uintptr(x), uintptr(y), uintptr(w), uintptr(h), wnd, uintptr(id), inst, 0)
	call(u, "SendMessageW", a, 0x30, call(g, "GetStockObject", 17), 1)
	return a
}
func invalidate() { call(u, "InvalidateRect", wnd, 0, 0) }
func stream(raw string, stop chan struct{}) {
	defer func() {
		mu.Lock()
		if videoStop == stop {
			videoStop = nil
		}
		mu.Unlock()
	}()
	a := strings.TrimSpace(raw)
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	v, e := url.Parse(a)
	if e != nil || v.Host == "" || (v.Scheme != "http" && v.Scheme != "https") {
		setStatus("Invalid screen URL")
		return
	}
	if v.Path == "" || v.Path == "/" {
		v.Path = "/stream.mjpeg"
	}
	req, e := http.NewRequest("GET", v.String(), nil)
	if e != nil {
		setStatus(e.Error())
		return
	}
	ctx, cancel := contextFor(stop)
	defer cancel()
	req = req.WithContext(ctx)
	tr := &http.Transport{ResponseHeaderTimeout: 8 * time.Second}
	defer tr.CloseIdleConnections()
	res, e := (&http.Client{Transport: tr}).Do(req)
	if e != nil {
		setStatus("Video: " + e.Error())
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		setStatus("Video HTTP " + res.Status)
		return
	}
	setStatus("Video connected. Click picture to send keys. F8 releases mouse.")
	buf := make([]byte, 32768)
	var pending []byte
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			pending = append(pending, buf[:n]...)
			for {
				a := bytes.Index(pending, []byte{255, 216})
				if a < 0 {
					if len(pending) > 1 {
						pending = pending[len(pending)-1:]
					}
					break
				}
				pending = pending[a:]
				b := bytes.Index(pending[2:], []byte{255, 217})
				if b < 0 {
					if len(pending) > 12<<20 {
						setStatus("Frame too large")
						return
					}
					break
				}
				b += 4
				frame := pending[:b]
				pending = pending[b:]
				cfg, er := jpeg.DecodeConfig(bytes.NewReader(frame))
				if er != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
					continue
				}
				img, er := jpeg.Decode(bytes.NewReader(frame))
				if er == nil {
					show(img)
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				setStatus("Video stopped: " + err.Error())
			}
			return
		}
	}
}
func show(img image.Image) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b1, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := (y*w + x) * 4
			out[i] = byte(b1 >> 8)
			out[i+1] = byte(g >> 8)
			out[i+2] = byte(r >> 8)
		}
	}
	mu.Lock()
	pixels, iw, ih = out, w, h
	mu.Unlock()
	invalidate()
}
func paintWindow(h uintptr) {
	var ps paint
	dc := call(u, "BeginPaint", h, p(&ps))
	var r rect
	call(u, "GetClientRect", h, p(&r))
	rr := rect{8, 150, r.R - 8, r.B - 36}
	if rr.B > rr.T {
		call(u, "FillRect", dc, p(&rr), call(g, "GetStockObject", 4))
		mu.Lock()
		if len(pixels) > 0 {
			w, hh := int(rr.R-rr.L), int(rr.B-rr.T)
			if w*ih > hh*iw {
				w = hh * iw / ih
			} else {
				hh = w * ih / iw
			}
			info := bitmap{Size: 40, Width: int32(iw), Height: -int32(ih), Planes: 1, Bits: 32}
			call(g, "SetStretchBltMode", dc, 4)
			call(g, "StretchDIBits", dc, uintptr(int(rr.L)+(int(rr.R-rr.L)-w)/2), uintptr(int(rr.T)+(int(rr.B-rr.T)-hh)/2), uintptr(w), uintptr(hh), 0, 0, uintptr(iw), uintptr(ih), uintptr(unsafe.Pointer(&pixels[0])), p(&info), 0, 0x00CC0020)
		}
		mu.Unlock()
	}
	call(u, "EndPaint", h, p(&ps))
}
func toggleVideo() {
	mu.Lock()
	if videoStop != nil {
		close(videoStop)
		videoStop = nil
		pixels = nil
		mu.Unlock()
		invalidate()
		setStatus("Video stopped")
		return
	}
	stop := make(chan struct{})
	videoStop = stop
	mu.Unlock()
	go stream(text(edits[0]), stop)
}
func chooseDLL() string {
	a := strings.TrimSpace(text(edits[2]))
	if a != "" {
		return a
	}
	exe, _ := os.Executable()
	f := filepath.Join(filepath.Dir(exe), "libusb-1.0.dll")
	if _, e := os.Stat(f); e == nil {
		return f
	}
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, "Downloads", "scrcpy*", "scrcpy*", "libusb-1.0.dll"))
	if len(matches) == 0 {
		matches, _ = filepath.Glob(filepath.Join(home, "Downloads", "scrcpy*", "libusb-1.0.dll"))
	}
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}
func usbAction(scan bool) {
	mu.Lock()
	if busy {
		mu.Unlock()
		return
	}
	if device != nil {
		if !scan {
			device.close()
			device = nil
			keyset = map[byte]bool{}
			mods = 0
			mu.Unlock()
			setStatus("USB disconnected")
			return
		}
		mu.Unlock()
		setStatus("Disconnect USB before scanning")
		return
	}
	busy = true
	mu.Unlock()
	mouseEnabled = call(u, "SendMessageW", buttons[6], 0xF0, 0, 0) == 1
	dll := chooseDLL()
	serial := strings.TrimSpace(text(edits[1]))
	go func() {
		defer func() { mu.Lock(); busy = false; mu.Unlock() }()
		if dll == "" {
			setStatus("libusb DLL not found. Use path from official scrcpy package.")
			return
		}
		d, ls, e := openUSB(dll, serial, scan, mouseEnabled)
		if e != nil {
			setStatus(e.Error())
			return
		}
		if scan {
			call(u, "MessageBoxW", wnd, s(strings.Join(ls, "\r\n")), s("USB devices: copy serial into Serial field"), 0)
			return
		}
		mu.Lock()
		device = d
		mu.Unlock()
		setStatus("USB connected. Click viewer. Ctrl+V types PC text (US layout).")
	}()
}
func send(id int, b []byte) {
	if device != nil {
		if e := device.send(id, b); e != nil {
			device.close()
			device = nil
			keyset = map[byte]bool{}
			mods = 0
			setStatus("USB lost: " + e.Error() + ". Reconnect USB.")
		}
	}
}
func keyboard() {
	b := make([]byte, 8)
	b[0] = mods
	i := 2
	for x := range keyset {
		if i >= 8 {
			break
		}
		b[i] = x
		i++
	}
	send(1, b)
}
func hid(v uintptr) byte {
	if v >= 65 && v <= 90 {
		return byte(v - 65 + 4)
	}
	if v >= 49 && v <= 57 {
		return byte(v - 49 + 30)
	}
	m := map[uintptr]byte{48: 39, 13: 40, 27: 41, 8: 42, 9: 43, 32: 44, 189: 45, 187: 46, 219: 47, 221: 48, 220: 49, 186: 51, 222: 52, 192: 53, 188: 54, 190: 55, 191: 56, 45: 73, 36: 74, 33: 75, 46: 76, 35: 77, 34: 78, 39: 79, 37: 80, 40: 81, 38: 82}
	return m[v]
}
func ascii(c rune) (byte, byte) {
	if c >= 'a' && c <= 'z' {
		return 0, byte(c - 'a' + 4)
	}
	if c >= 'A' && c <= 'Z' {
		return 2, byte(c - 'A' + 4)
	}
	for i, x := range "1234567890" {
		if x == c {
			return 0, byte(30 + i)
		}
	}
	for i, x := range "!@#$%^&*()" {
		if x == c {
			return 2, byte(30 + i)
		}
	}
	for i, x := range "-=[]\\;`',./" {
		if x == c {
			return 0, []byte{45, 46, 47, 48, 49, 51, 53, 52, 54, 55, 56}[i]
		}
	}
	for i, x := range "_+{}|:~\"<>?" {
		if x == c {
			return 2, []byte{45, 46, 47, 48, 49, 51, 53, 52, 54, 55, 56}[i]
		}
	}
	switch c {
	case ' ':
		return 0, 44
	case '\n':
		return 0, 40
	case '\t':
		return 0, 43
	}
	return 0, 0
}
func clipboard() string {
	if call(u, "OpenClipboard", wnd) == 0 {
		return ""
	}
	defer call(u, "CloseClipboard")
	h := call(u, "GetClipboardData", 13)
	if h == 0 {
		return ""
	}
	ptr := call(k, "GlobalLock", h)
	if ptr == 0 {
		return ""
	}
	defer call(k, "GlobalUnlock", h)
	sz := call(k, "GlobalSize", h) / 2
	if sz > 100000 {
		sz = 100000
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), int(sz)))
}
func paste() {
	mu.Lock()
	if device == nil || pasting {
		mu.Unlock()
		setStatus("Connect USB first or wait for current paste")
		return
	}
	mu.Unlock()
	t := strings.ReplaceAll(strings.ReplaceAll(clipboard(), "\r\n", "\n"), "\r", "\n")
	if len(t) > 3000 {
		setStatus("Paste limited to 3000 ASCII characters")
		return
	}
	for _, c := range t {
		_, h := ascii(c)
		if h == 0 {
			setStatus("Paste contains unsupported non-ASCII characters")
			return
		}
	}
	mu.Lock()
	pasting = true
	cancelPaste = false
	mods = 0
	keyset = map[byte]bool{}
	keyboard()
	mu.Unlock()
	go func() {
		defer func() { mu.Lock(); pasting = false; mu.Unlock() }()
		for _, c := range t {
			mu.Lock()
			if device == nil || cancelPaste {
				mu.Unlock()
				setStatus("Paste stopped")
				return
			}
			m, h := ascii(c)
			send(1, []byte{m, 0, h, 0, 0, 0, 0, 0})
			send(1, make([]byte, 8))
			mu.Unlock()
			time.Sleep(8 * time.Millisecond)
		}
		setStatus("Paste typed. Check phone text.")
	}()
}
func key(v uintptr, down bool) {
	if v == 119 && down {
		mu.Lock()
		mouseButtons = 0
		send(2, []byte{0, 0, 0, 0})
		mouseDown = false
		tracking = false
		mu.Unlock()
		call(u, "ReleaseCapture")
		return
	}
	if v == 27 && down {
		mu.Lock()
		if pasting {
			cancelPaste = true
			mu.Unlock()
			return
		}
		mu.Unlock()
	}
	if v == 86 && down && call(u, "GetKeyState", 17)&0x8000 != 0 {
		paste()
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if busy || device == nil || pasting {
		return
	}
	var m byte
	switch v {
	case 16:
		m = 2
	case 17:
		m = 1
	case 18:
		m = 4
	case 91, 92:
		m = 8
	}
	if m != 0 {
		if down {
			mods |= m
		} else {
			mods &= ^m
		}
	} else {
		h := hid(v)
		if h == 0 {
			return
		}
		if down {
			keyset[h] = true
		} else {
			delete(keyset, h)
		}
	}
	keyboard()
}
func clamp(v int) byte {
	if v > 127 {
		v = 127
	}
	if v < -127 {
		v = -127
	}
	return byte(int8(v))
}
func mouse(m uint32, l uintptr, w uintptr) {
	x, y := int(int16(l)), int(int16(l>>16))
	if m == 0x201 || m == 0x204 || m == 0x207 {
		if y < 150 {
			return
		}
		call(u, "SetFocus", wnd)
		call(u, "SetCapture", wnd)
		mouseDown = true
		lastX = x
		lastY = y
	}
	if !mouseEnabled {
		return
	}
	if m == 0x200 && !mouseDown {
		if y < 150 {
			tracking = false
			return
		}
		if !tracking {
			lastX = x
			lastY = y
			tracking = true
			return
		}
	}
	if !mouseDown && m != 0x200 && m != 0x20a {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if device == nil {
		return
	}
	var dx, dy, wh int
	switch m {
	case 0x201:
		mouseButtons |= 1
	case 0x202:
		mouseButtons &= ^byte(1)
	case 0x204:
		mouseButtons |= 2
	case 0x205:
		mouseButtons &= ^byte(2)
	case 0x207:
		mouseButtons |= 4
	case 0x208:
		mouseButtons &= ^byte(4)
	case 0x200:
		dx = x - lastX
		dy = y - lastY
	case 0x20a:
		wh = int(int16(w>>16)) / 120
	}
	lastX, lastY = x, y
	send(2, []byte{mouseButtons, clamp(dx), clamp(dy), clamp(wh)})
	if mouseButtons == 0 && m != 0x200 {
		mouseDown = false
		call(u, "ReleaseCapture")
	}
}
func proc(h uintptr, m uint32, w, l uintptr) uintptr {
	switch m {
	case 0x8001:
		statusMu.Lock()
		v := statusText
		statusMu.Unlock()
		call(u, "SetWindowTextW", status, s(v))
		return 0
	case 0x0005:
		if status != 0 {
			call(u, "MoveWindow", status, 8, uintptr(uint16(l>>16)-30), uintptr(uint16(l)-16), 25, 1)
		}
		invalidate()
	case 0x000f:
		paintWindow(h)
		return 0
	case 0x0111:
		switch w & 0xffff {
		case 101:
			toggleVideo()
		case 102:
			usbAction(true)
		case 103:
			usbAction(false)
		case 104:
			paste()
		case 105:
			call(u, "SetFocus", wnd)
		case 108:
			mu.Lock()
			cancelPaste = true
			mu.Unlock()
		case 106:
			call(u, "MessageBoxW", wnd, s("Use the screen URL shown on Android. USB: WinUSB driver and official libusb DLL required. Scan USB, then enter exact serial or VID:PID. Mouse is optional, relative (not absolute). F8 releases capture. Paste is ASCII US layout."), s("OpenDroidLink help"), 0)
		}
		return 0
	case 0x100, 0x104:
		key(w, true)
		return 0
	case 0x101, 0x105:
		key(w, false)
		return 0
	case 0x0008:
		mu.Lock()
		mods = 0
		keyset = map[byte]bool{}
		mouseButtons = 0
		tracking = false
		cancelPaste = true
		keyboard()
		send(2, []byte{0, 0, 0, 0})
		mu.Unlock()
	case 0x200, 0x201, 0x202, 0x204, 0x205, 0x207, 0x208, 0x20a:
		mouse(m, l, w)
		return 0
	case 0x0002:
		call(u, "PostQuitMessage", 0)
		return 0
	}
	return call(u, "DefWindowProcW", h, uintptr(m), w, l)
}
func main() {
	runtime.LockOSThread()
	inst = call(k, "GetModuleHandleW", 0)
	class := s("OpenDroidLinkNative")
	c := wc{Proc: syscall.NewCallback(proc), Instance: inst, Cursor: call(u, "LoadCursorW", 0, 32512), Bg: 6, Name: class}
	call(u, "RegisterClassW", p(&c))
	wnd = call(u, "CreateWindowExW", 0, class, s("OpenDroidLink 0.3 Preview"), 0xcf0000, 100, 50, 880, 760, 0, 0, inst, 0)
	control("STATIC", "Screen URL", 0, 10, 12, 100, 24, 0)
	edits[0] = control("EDIT", "", 0x800000|0x80, 110, 10, 520, 25, 0)
	buttons[0] = control("BUTTON", "Video connect / stop", 0, 640, 10, 205, 26, 101)
	control("STATIC", "USB serial / ID", 0, 10, 44, 100, 24, 0)
	edits[1] = control("EDIT", "", 0x800000|0x80, 110, 42, 520, 25, 0)
	buttons[1] = control("BUTTON", "Scan USB", 0, 640, 42, 98, 26, 102)
	buttons[2] = control("BUTTON", "USB connect", 0, 744, 42, 101, 26, 103)
	control("STATIC", "libusb DLL", 0, 10, 76, 100, 24, 0)
	edits[2] = control("EDIT", "", 0x800000|0x80, 110, 74, 520, 25, 0)
	buttons[3] = control("BUTTON", "Paste PC text", 0, 640, 74, 205, 26, 104)
	buttons[4] = control("BUTTON", "Focus keyboard", 0, 110, 108, 180, 28, 105)
	buttons[5] = control("BUTTON", "Help", 0, 300, 108, 120, 28, 106)
	buttons[6] = control("BUTTON", "Enable USB mouse", 3, 430, 108, 145, 28, 107)
	buttons[7] = control("BUTTON", "Cancel paste", 0, 590, 108, 130, 28, 108)
	status = control("STATIC", "Enter Android screen URL and connect USB.", 0, 8, 680, 840, 25, 0)
	call(u, "ShowWindow", wnd, 5)
	call(u, "UpdateWindow", wnd)
	var m msg
	for call(u, "GetMessageW", p(&m), 0, 0, 0) > 0 {
		call(u, "TranslateMessage", p(&m))
		call(u, "DispatchMessageW", p(&m))
	}
	mu.Lock()
	if device != nil {
		device.close()
	}
	mu.Unlock()
}
