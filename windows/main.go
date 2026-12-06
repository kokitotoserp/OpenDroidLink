// MIT licensed. Windows native UI, local screen viewer and AOA HID input.
package main

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	u                                = syscall.NewLazyDLL("user32.dll")
	g                                = syscall.NewLazyDLL("gdi32.dll")
	k                                = syscall.NewLazyDLL("kernel32.dll")
	wnd                              uintptr
	edits                            [3]uintptr
	buttons                          [8]uintptr
	status                           uintptr
	inst                             uintptr
	mu                               sync.Mutex
	pixels                           []byte
	iw, ih                           int
	videoStop                        chan struct{}
	device                           *USB
	keyset                           = map[byte]bool{}
	mods                             byte
	mouseButtons                     byte
	lastX, lastY                     int
	mouseDown                        bool
	busy                             bool
	pasting                          bool
	cancelPaste                      bool
	mouseEnabled                     bool
	touchEnabled                     bool
	touchDown                        bool
	touchX, touchY                   uint16
	tracking                         bool
	statusMu                         sync.Mutex
	statusText                       string
	scanMu                           sync.Mutex
	scanResults                      []string
	ui                               = map[int]uintptr{}
	viewer                           rect
	phoneRight                       = true
	viewerPercent                    = 42
	frameQueued                      atomic.Bool
	backDC, backBitmap, backOld      uintptr
	backW, backH                     int
	fontBody, fontTitle, fontSection uintptr
	videoState, usbState             string = "Video: disconnected", "USB: disconnected"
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
	if id != 0 {
		ui[id] = a
	}
	font := fontBody
	if id == 201 {
		font = fontTitle
	}
	if id == 203 || id == 206 || id == 210 || id == 213 {
		font = fontSection
	}
	if font == 0 {
		font = call(g, "GetStockObject", 17)
	}
	call(u, "SendMessageW", a, 0x30, font, 1)
	return a
}

// Coalesce worker frame notifications; only the UI thread reads viewer geometry.
func invalidate() {
	if frameQueued.CompareAndSwap(false, true) {
		if call(u, "PostMessageW", wnd, 0x8005, 0, 0) == 0 {
			frameQueued.Store(false)
		}
	}
}
func freeBackBuffer() {
	if backDC != 0 {
		if backOld != 0 {
			call(g, "SelectObject", backDC, backOld)
		}
		if backBitmap != 0 {
			call(g, "DeleteObject", backBitmap)
		}
		call(g, "DeleteDC", backDC)
	}
	backDC, backBitmap, backOld, backW, backH = 0, 0, 0, 0, 0
}
func ensureBackBuffer(dc uintptr, w, h int) bool {
	if backDC != 0 && backW == w && backH == h {
		return true
	}
	freeBackBuffer()
	backDC = call(g, "CreateCompatibleDC", dc)
	if backDC == 0 {
		return false
	}
	backBitmap = call(g, "CreateCompatibleBitmap", dc, uintptr(w), uintptr(h))
	if backBitmap == 0 {
		freeBackBuffer()
		return false
	}
	backOld = call(g, "SelectObject", backDC, backBitmap)
	if backOld == 0 || backOld == ^uintptr(0) {
		backOld = 0
		freeBackBuffer()
		return false
	}
	backW, backH = w, h
	return true
}
func stream(raw string, stop chan struct{}) {
	defer func() {
		mu.Lock()
		if videoStop == stop {
			videoStop = nil
			pixels = nil
			call(u, "PostMessageW", wnd, 0x8003, 0, 0)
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
		setStatus("Invalid screen request")
		return
	}
	ctx, cancel := contextFor(stop)
	defer cancel()
	req = req.WithContext(ctx)
	tr := &http.Transport{ResponseHeaderTimeout: 8 * time.Second}
	defer tr.CloseIdleConnections()
	res, e := (&http.Client{Transport: tr}).Do(req)
	if e != nil {
		setStatus("Video connection failed. Check IP, port and active sharing session.")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		setStatus("Video HTTP " + res.Status)
		return
	}
	call(u, "PostMessageW", wnd, 0x8003, 1, 0)
	setStatus("Video connected. Connect USB to control the phone.")
	// Decode only the newest complete frame if the CPU falls behind.
	frames := make(chan []byte, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case frame, ok := <-frames:
				if !ok {
					return
				}
				cfg, er := jpeg.DecodeConfig(bytes.NewReader(frame))
				if er != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
					continue
				}
				img, er := jpeg.Decode(bytes.NewReader(frame))
				if er == nil {
					show(img, stop)
				}
			}
		}
	}()
	defer func() { close(frames); <-done }()
	buf := make([]byte, 65536)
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
				frame := append([]byte(nil), pending[:b]...)
				pending = pending[b:]
				select {
				case frames <- frame:
				default:
					select {
					case <-frames:
					default:
					}
					select {
					case frames <- frame:
					default:
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				setStatus("Video stream ended. Connect again if needed.")
			}
			return
		}
	}
}
func show(img image.Image, stop chan struct{}) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	// draw.Draw has an optimized YCbCr conversion for JPEG images.
	// Convert RGBA to the BGRA byte order required by Win32 DIBs.
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	out := rgba.Pix
	for i := 0; i < len(out); i += 4 {
		out[i], out[i+2] = out[i+2], out[i]
	}
	mu.Lock()
	if videoStop != stop {
		mu.Unlock()
		return
	}
	pixels, iw, ih = out, w, h
	mu.Unlock()
	invalidate()
}
func paintWindow(h uintptr) {
	var ps paint
	dc := call(u, "BeginPaint", h, p(&ps))
	defer call(u, "EndPaint", h, p(&ps))
	rr := viewer
	vw, vh := int(rr.R-rr.L), int(rr.B-rr.T)
	if dc == 0 || vw <= 0 || vh <= 0 || ps.R.R <= rr.L || ps.R.L >= rr.R || ps.R.B <= rr.T || ps.R.T >= rr.B {
		return
	}
	// Frames are immutable once published: release the USB/frame mutex before rendering.
	mu.Lock()
	pix, fw, fh := pixels, iw, ih
	mu.Unlock()
	// If GDI cannot allocate a back buffer, leave the previous image on screen.
	if !ensureBackBuffer(dc, vw, vh) {
		return
	}
	local := rect{0, 0, int32(vw), int32(vh)}
	call(u, "FillRect", backDC, p(&local), call(g, "GetStockObject", 4))
	if fw > 0 && fh > 0 && len(pix) >= fw*fh*4 {
		fit := imageRect(local, fw, fh)
		w, hh := int(fit.R-fit.L), int(fit.B-fit.T)
		if w > 0 && hh > 0 {
			info := bitmap{Size: 40, Width: int32(fw), Height: -int32(fh), Planes: 1, Bits: 32}
			// HALFTONE improves text legibility when the viewer is scaled.
			call(g, "SetStretchBltMode", backDC, 4)
			call(g, "SetBrushOrgEx", backDC, 0, 0, 0)
			call(g, "StretchDIBits", backDC, uintptr(fit.L), uintptr(fit.T), uintptr(w), uintptr(hh), 0, 0, uintptr(fw), uintptr(fh), uintptr(unsafe.Pointer(&pix[0])), p(&info), 0, 0x00CC0020)
			runtime.KeepAlive(pix)
		}
	}
	// Present the complete image and letterbox in one operation; no visible black clear.
	call(g, "BitBlt", dc, uintptr(rr.L), uintptr(rr.T), uintptr(vw), uintptr(vh), backDC, 0, 0, 0x00CC0020)
}
func toggleVideo() {
	releaseTouch()
	mu.Lock()
	if videoStop != nil {
		close(videoStop)
		videoStop = nil
		pixels = nil
		mu.Unlock()
		invalidate()
		call(u, "PostMessageW", wnd, 0x8003, 0, 0)
		setStatus("Video stopped")
		return
	}
	stop := make(chan struct{})
	videoStop = stop
	mu.Unlock()
	go stream(text(edits[0]), stop)
}
func chooseDLL() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	f := filepath.Join(filepath.Dir(exe), "libusb-1.0.dll")
	if fi, e := os.Stat(f); e == nil && !fi.IsDir() {
		return f
	}
	return ""
}
func refreshDLL() string {
	f := chooseDLL()
	label := "DLL missing - place libusb-1.0.dll beside EXE"
	if f != "" {
		label = "Local libusb-1.0.dll found"
	}
	call(u, "SetWindowTextW", ui[209], s(label))
	return f
}
func usbAction(scan bool) {
	mu.Lock()
	if busy {
		mu.Unlock()
		return
	}
	if device != nil {
		if !scan {
			if touchDown {
				send(2, touchReport(touchX, touchY, false))
				touchDown = false
			}
			if device != nil {
				device.close()
			}
			device = nil
			keyset = map[byte]bool{}
			mods = 0
			mu.Unlock()
			call(u, "PostMessageW", wnd, 0x8004, 0, 0)
			setStatus("USB disconnected")
			return
		}
		mu.Unlock()
		setStatus("Disconnect USB before scanning")
		return
	}
	busy = true
	mu.Unlock()
	mode := int(call(u, "SendMessageW", buttons[6], 0x147, 0, 0)) // CB_GETCURSEL
	if mode < inputKeyboard || mode > inputTouch {
		mode = inputKeyboard
	}
	if !scan {
		mouseEnabled = mode == inputRelative
		touchEnabled = mode == inputTouch
	}
	dll := refreshDLL()
	serial := selectedUSB(text(edits[1]))
	go func() {
		defer func() { mu.Lock(); busy = false; mu.Unlock() }()
		if dll == "" {
			setStatus("Missing libusb-1.0.dll beside OpenDroidLink.exe.")
			return
		}
		d, ls, e := openUSB(dll, serial, scan, mode)
		if e != nil {
			setStatus(e.Error())
			return
		}
		if scan {
			scanMu.Lock()
			scanResults = append([]string(nil), ls...)
			scanMu.Unlock()
			call(u, "PostMessageW", wnd, 0x8002, 0, 0)
			return
		}
		mu.Lock()
		device = d
		mu.Unlock()
		call(u, "PostMessageW", wnd, 0x8004, 1, 0)
		if mode == inputTouch {
			setStatus("USB connected: Direct touch (experimental). Test on phone home screen.")
		} else {
			setStatus("USB connected. Click viewer. Ctrl+V types PC text (US layout).")
		}
	}()
}

// Accept either a manually entered serial/VID:PID or a scanned display label.
func selectedUSB(v string) string {
	parts := strings.Split(v, " | ")
	if len(parts) >= 3 {
		if serial := strings.TrimSpace(parts[len(parts)-1]); serial != "" {
			return serial
		}
		return strings.TrimSpace(parts[len(parts)-2])
	}
	return strings.TrimSpace(v)
}
func send(id int, b []byte) {
	if device != nil {
		if e := device.send(id, b); e != nil {
			device.close()
			device = nil
			keyset = map[byte]bool{}
			mods = 0
			call(u, "PostMessageW", wnd, 0x8004, 0, 0)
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
		if touchEnabled {
			releaseTouch()
			return
		}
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

// Release outside the mutex: ReleaseCapture may synchronously dispatch a message.
func releaseTouch() {
	if !touchEnabled || !touchDown {
		return
	}
	touchDown = false
	mu.Lock()
	send(2, touchReport(touchX, touchY, false))
	mu.Unlock()
	call(u, "ReleaseCapture")
}
func directMouse(m uint32, l uintptr) {
	x, y := int(int16(l)), int(int16(l>>16))
	if m != 0x201 && m != 0x202 && m != 0x200 {
		return
	}
	if m == 0x202 {
		releaseTouch()
		return
	}
	if m == 0x200 && !touchDown {
		return
	}
	mu.Lock()
	fw, fh := iw, ih
	ready := device != nil && len(pixels) > 0
	mu.Unlock()
	if !ready {
		releaseTouch()
		return
	}
	tx, ty, ok := touchCoords(imageRect(viewer, fw, fh), x, y, touchDown)
	if !ok {
		return
	}
	if m == 0x201 {
		call(u, "SetFocus", wnd)
		call(u, "SetCapture", wnd)
		touchDown = true
	}
	if m == 0x200 && tx == touchX && ty == touchY {
		return
	}
	touchX, touchY = tx, ty
	mu.Lock()
	send(2, touchReport(tx, ty, true))
	lost := device == nil
	mu.Unlock()
	if lost {
		releaseTouch()
	}
}
func mouse(m uint32, l uintptr, w uintptr) {
	if touchEnabled {
		directMouse(m, l)
		return
	}
	x, y := int(int16(l)), int(int16(l>>16))
	if m == 0x20a {
		pt := point{int32(x), int32(y)}
		call(u, "ScreenToClient", wnd, uintptr(unsafe.Pointer(&pt)))
		x, y = int(pt.X), int(pt.Y)
		if !insideViewer(x, y) {
			return
		}
	}
	if m == 0x201 || m == 0x204 || m == 0x207 {
		if !insideViewer(x, y) {
			return
		}
		call(u, "SetFocus", wnd)
		if !mouseEnabled {
			return
		}
		call(u, "SetCapture", wnd)
		mouseDown = true
		lastX = x
		lastY = y
	}
	if !mouseEnabled {
		return
	}
	if m == 0x200 && !mouseDown {
		if !insideViewer(x, y) {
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
	case 0x8005:
		frameQueued.Store(false)
		rr := viewer
		if rr.R > rr.L && rr.B > rr.T {
			call(u, "InvalidateRect", h, p(&rr), 0)
		}
		return 0
	case 0x8003:
		if w == 1 {
			videoState = "Video: connected"
		} else {
			videoState = "Video: disconnected"
		}
		updateConnections()
		invalidate()
		return 0
	case 0x8004:
		call(u, "EnableWindow", buttons[6], uintptr(1-w))
		if w == 0 {
			releaseTouch()
		}
		if w == 1 {
			usbState = "USB: connected"
		} else {
			usbState = "USB: disconnected"
		}
		updateConnections()
		return 0
	case 0x0024:
		type limits struct{ Reserved, MaxSize, MaxPos, MinTrack, MaxTrack point }
		v := (*limits)(unsafe.Pointer(l))
		v.MinTrack = point{780, 710}
		return 0
	case 0x8002:
		scanMu.Lock()
		list := append([]string(nil), scanResults...)
		scanMu.Unlock()
		previous := selectedUSB(text(edits[1]))
		call(u, "SendMessageW", edits[1], 0x14B, 0, 0) // CB_RESETCONTENT
		selected := false
		for _, item := range list {
			idx := call(u, "SendMessageW", edits[1], 0x143, 0, s(item)) // CB_ADDSTRING
			if previous != "" && strings.EqualFold(selectedUSB(item), previous) && !selected {
				call(u, "SendMessageW", edits[1], 0x14E, idx, 0) // CB_SETCURSEL
				selected = true
			}
		}
		if !selected {
			call(u, "SetWindowTextW", edits[1], s(previous))
		}
		if len(list) == 0 {
			setStatus("No accessible USB devices found. Check cable and driver.")
			return 0
		}
		call(u, "SetFocus", edits[1])
		call(u, "SendMessageW", edits[1], 0x14F, 1, 0) // CB_SHOWDROPDOWN
		setStatus("Select your Android phone in the USB list, then click USB connect.")
		return 0
	case 0x8001:
		statusMu.Lock()
		v := statusText
		statusMu.Unlock()
		call(u, "SetWindowTextW", status, s(v))
		return 0
	case 0x0005:
		releaseTouch()
		if status != 0 {
			layout()
		}
		call(u, "InvalidateRect", wnd, 0, 1)
		return 0
	case 0x000f:
		paintWindow(h)
		return 0
	case 0x0111:
		switch w & 0xffff {
		case 110:
			if copyText(selectedUSB(text(edits[1]))) {
				setStatus("USB serial / ID copied")
			}
		case 111:
			if copyText(strings.TrimSpace(text(edits[0]))) {
				setStatus("Private connection URL copied")
			}
		case 112:
			call(u, "SetWindowTextW", edits[0], s(strings.TrimSpace(clipboard())))
		case 113:
			releaseTouch()
			phoneRight = !phoneRight
			layout()
			call(u, "InvalidateRect", wnd, 0, 1)
		case 114:
			releaseTouch()
			if viewerPercent > 30 {
				viewerPercent -= 6
			}
			layout()
			call(u, "InvalidateRect", wnd, 0, 1)
		case 115:
			releaseTouch()
			if viewerPercent < 66 {
				viewerPercent += 6
			}
			layout()
			call(u, "InvalidateRect", wnd, 0, 1)
		case 101:
			toggleVideo()
		case 102:
			usbAction(true)
		case 103:
			releaseTouch()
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
			call(u, "MessageBoxW", wnd, s("Use the screen URL shown on Android. USB: use WinUSB driver where needed. Put libusb-1.0.dll beside this EXE. Select your phone only. Scan USB, then choose your phone from the dropdown (or enter exact serial or VID:PID). Use Move left/right and +/- to adjust viewer. Choose Keyboard only, Relative mouse, or Direct touch (experimental), before connecting USB. Direct touch supports single taps and drag if Android maps the external HID touchscreen to its display. Click inside the image, not the black border. F8 releases capture. Paste is ASCII US layout."), s("OpenDroidLink help"), 0)
		}
		return 0
	case 0x100, 0x104:
		key(w, true)
		return 0
	case 0x101, 0x105:
		key(w, false)
		return 0
	case 0x001f, 0x0215: // cancel mode / capture changed
		if touchEnabled && touchDown {
			releaseTouch()
		}
		return 0
	case 0x0008:
		releaseTouch()
		mu.Lock()
		mods = 0
		keyset = map[byte]bool{}
		mouseButtons = 0
		tracking = false
		cancelPaste = true
		keyboard()
		if mouseEnabled {
			send(2, []byte{0, 0, 0, 0})
		}
		mu.Unlock()
	case 0x200, 0x201, 0x202, 0x204, 0x205, 0x207, 0x208, 0x20a:
		mouse(m, l, w)
		return 0
	case 0x0002:
		releaseTouch()
		freeBackBuffer()
		call(u, "PostQuitMessage", 0)
		return 0
	}
	return call(u, "DefWindowProcW", h, uintptr(m), w, l)
}
func insideViewer(x, y int) bool {
	return x >= int(viewer.L) && x < int(viewer.R) && y >= int(viewer.T) && y < int(viewer.B)
}
func copyText(v string) bool {
	if v == "" {
		setStatus("Nothing to copy")
		return false
	}
	b, e := syscall.UTF16FromString(v)
	if e != nil {
		return false
	}
	if call(u, "OpenClipboard", wnd) == 0 {
		setStatus("Clipboard busy. Try again.")
		return false
	}
	defer call(u, "CloseClipboard")
	h := call(k, "GlobalAlloc", 0x42, uintptr(len(b)*2))
	if h == 0 {
		return false
	}
	q := call(k, "GlobalLock", h)
	if q == 0 {
		call(k, "GlobalFree", h)
		return false
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(q)), len(b)), b)
	call(k, "GlobalUnlock", h)
	if call(u, "EmptyClipboard") == 0 || call(u, "SetClipboardData", 13, h) == 0 {
		call(k, "GlobalFree", h)
		setStatus("Copy failed")
		return false
	}
	return true
}
func updateConnections() { call(u, "SetWindowTextW", ui[202], s(videoState+"   |   "+usbState)) }
func move(id, x, y, w, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	call(u, "MoveWindow", ui[id], uintptr(x), uintptr(y), uintptr(w), uintptr(h), 1)
}
func layout() {
	var r rect
	call(u, "GetClientRect", wnd, p(&r))
	w, h := int(r.R), int(r.B)
	if w < 100 || h < 100 {
		return
	}
	pad, gap := 20, 20
	usable := w - 2*pad - gap
	vw := usable * viewerPercent / 100
	if vw < 245 {
		vw = 245
	}
	if vw > usable-340 {
		vw = usable - 340
	}
	cw := usable - vw
	cx, vx := pad, pad+cw+gap
	if !phoneRight {
		vx = pad
		cx = pad + vw + gap
	}
	viewer = rect{int32(vx), 84, int32(vx + vw), int32(h - 42)}
	move(201, cx, 14, cw, 32)
	move(202, cx, 50, cw, 24)
	move(203, cx, 88, cw, 24)
	move(204, cx, 116, cw, 20)
	move(301, cx, 140, cw, 30)
	half := (cw - 8) / 2
	move(111, cx, 178, half, 30)
	move(112, cx+half+8, 178, cw-half-8, 30)
	move(101, cx, 216, cw, 34)
	move(206, cx, 270, cw, 24)
	move(207, cx, 299, cw, 20)
	move(109, cx, 323, cw, 240)
	move(102, cx, 359, half, 30)
	move(110, cx+half+8, 359, cw-half-8, 30)
	move(107, cx, 397, cw, 130)
	move(103, cx, 429, cw, 34)
	move(209, cx, 468, cw, 24)
	move(210, cx, 502, cw, 24)
	move(104, cx, 532, half, 30)
	move(108, cx+half+8, 532, cw-half-8, 30)
	move(105, cx, 570, half, 30)
	move(106, cx+half+8, 570, cw-half-8, 30)
	move(213, vx, 15, vw, 26)
	move(113, vx, 46, vw-104, 30)
	move(114, vx+vw-96, 46, 44, 30)
	move(115, vx+vw-44, 46, 44, 30)
	if phoneRight {
		call(u, "SetWindowTextW", ui[113], s("Move to left"))
	} else {
		call(u, "SetWindowTextW", ui[113], s("Move to right"))
	}
	move(214, pad, h-30, w-2*pad, 24)
}
func main() {
	runtime.LockOSThread()
	inst = call(k, "GetModuleHandleW", 0)
	fontBody = call(g, "CreateFontW", uintptr(int32ToUint(-16)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, s("Segoe UI"))
	fontTitle = call(g, "CreateFontW", uintptr(int32ToUint(-25)), 0, 0, 0, 700, 0, 0, 0, 1, 0, 0, 5, 0, s("Segoe UI"))
	fontSection = call(g, "CreateFontW", uintptr(int32ToUint(-17)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, s("Segoe UI"))
	class := s("OpenDroidLinkNative")
	c := wc{Proc: syscall.NewCallback(proc), Instance: inst, Cursor: call(u, "LoadCursorW", 0, 32512), Bg: 16, Name: class}
	call(u, "RegisterClassW", p(&c))
	wnd = call(u, "CreateWindowExW", 0, class, s("OpenDroidLink 0.4.4 Touch Preview"), 0xcf0000|0x02000000, 60, 40, 1080, 800, 0, 0, inst, 0)
	control("STATIC", "OpenDroidLink", 0, 0, 0, 1, 1, 201)
	control("STATIC", videoState+"   |   "+usbState, 0, 0, 0, 1, 1, 202)
	control("STATIC", "01   Screen sharing", 0, 0, 0, 1, 1, 203)
	control("STATIC", "Private URL from Android", 0, 0, 0, 1, 1, 204)
	edits[0] = control("EDIT", "", 0x800000|0x80|0x10000, 0, 0, 1, 1, 301)
	buttons[0] = control("BUTTON", "Connect / stop video", 0, 0, 0, 1, 1, 101)
	control("BUTTON", "Copy URL", 0, 0, 0, 1, 1, 111)
	control("BUTTON", "Paste URL", 0, 0, 0, 1, 1, 112)
	control("STATIC", "02   USB control", 0, 0, 0, 1, 1, 206)
	control("STATIC", "Select Android phone or enter serial", 0, 0, 0, 1, 1, 207)
	edits[1] = control("COMBOBOX", "", 0x200000|0x10000|0x40|2, 0, 0, 1, 240, 109)
	buttons[1] = control("BUTTON", "Scan USB", 0, 0, 0, 1, 1, 102)
	control("BUTTON", "Copy serial / ID", 0, 0, 0, 1, 1, 110)
	buttons[6] = control("COMBOBOX", "", 0x200000|0x10000|0x40|3, 0, 0, 1, 130, 107)
	for _, label := range []string{"Keyboard only", "Relative USB mouse", "Direct touch (experimental)"} {
		call(u, "SendMessageW", buttons[6], 0x143, 0, s(label))
	}
	call(u, "SendMessageW", buttons[6], 0x14E, 0, 0)
	buttons[2] = control("BUTTON", "Connect / disconnect USB", 0, 0, 0, 1, 1, 103)
	control("STATIC", "", 0, 0, 0, 1, 1, 209)
	control("STATIC", "03   Keyboard & clipboard", 0, 0, 0, 1, 1, 210)
	buttons[3] = control("BUTTON", "Paste PC text", 0, 0, 0, 1, 1, 104)
	buttons[7] = control("BUTTON", "Cancel paste", 0, 0, 0, 1, 1, 108)
	buttons[4] = control("BUTTON", "Focus keyboard", 0, 0, 0, 1, 1, 105)
	buttons[5] = control("BUTTON", "Help / F8", 0, 0, 0, 1, 1, 106)
	control("STATIC", "Phone viewer", 0, 0, 0, 1, 1, 213)
	control("BUTTON", "Move to left", 0, 0, 0, 1, 1, 113)
	control("BUTTON", "-", 0, 0, 0, 1, 1, 114)
	control("BUTTON", "+", 0, 0, 0, 1, 1, 115)
	status = control("STATIC", "Start screen sharing on Android, then paste the private URL here.", 0, 0, 0, 1, 1, 214)
	refreshDLL()
	layout()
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
	for _, f := range []uintptr{fontBody, fontTitle, fontSection} {
		if f != 0 {
			call(g, "DeleteObject", f)
		}
	}
}
func int32ToUint(v int32) uint32 { return uint32(v) }
