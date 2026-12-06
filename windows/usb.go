package main

import (
	"encoding/hex"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

type USB struct {
	dll         *syscall.DLL
	ctx, handle uintptr
	ids         []int
}
type desc struct {
	Length, Type                       byte
	BCD                                uint16
	Class, Sub, Protocol, Packet       byte
	VID, PID, Device                   uint16
	Manufacturer, Product, Serial, Num byte
}

func (d *USB) f(n string, a ...uintptr) uintptr {
	p, e := d.dll.FindProc(n)
	if e != nil {
		return ^uintptr(0)
	}
	r, _, _ := p.Call(a...)
	return r
}
func ptr(b []byte) uintptr {
	if len(b) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(&b[0]))
}
func (d *USB) str(i byte) string {
	if i == 0 {
		return ""
	}
	b := make([]byte, 256)
	n := int32(d.f("libusb_get_string_descriptor_ascii", d.handle, uintptr(i), ptr(b), 256))
	if n <= 0 || n > 256 {
		return ""
	}
	return string(b[:n])
}
func (d *USB) transfer(t, r, v, i int, b []byte) (int, error) {
	n := int32(d.f("libusb_control_transfer", d.handle, uintptr(t), uintptr(r), uintptr(v), uintptr(i), ptr(b), uintptr(len(b)), 1000))
	if n < 0 {
		return int(n), fmt.Errorf("libusb error %d (request %d)", n, r)
	}
	if int(n) != len(b) {
		return int(n), fmt.Errorf("short USB transfer %d/%d", n, len(b))
	}
	return int(n), nil
}
func (d *USB) send(id int, b []byte) error {
	for _, v := range d.ids {
		if v == id {
			_, e := d.transfer(0x40, 57, id, 0, b)
			return e
		}
	}
	return nil
}
func (d *USB) close() {
	if d.handle != 0 {
		for _, i := range d.ids {
			d.transfer(0x40, 55, i, 0, nil)
		}
		d.f("libusb_close", d.handle)
		d.handle = 0
	}
	if d.ctx != 0 {
		d.f("libusb_exit", d.ctx)
		d.ctx = 0
	}
	if d.dll != nil {
		d.dll.Release()
		d.dll = nil
	}
}
func openUSB(path, serial string, scan bool, mode int) (*USB, []string, error) {
	dll, e := syscall.LoadDLL(path)
	if e != nil {
		return nil, nil, e
	}
	d := &USB{dll: dll}
	ok := false
	defer func() {
		if !ok {
			d.close()
		}
	}()
	if int32(d.f("libusb_init", uintptr(unsafe.Pointer(&d.ctx)))) < 0 {
		return nil, nil, fmt.Errorf("libusb initialization failed")
	}
	var list uintptr
	n := int32(d.f("libusb_get_device_list", d.ctx, uintptr(unsafe.Pointer(&list))))
	if n < 0 {
		return nil, nil, fmt.Errorf("USB scan failed %d", n)
	}
	defer d.f("libusb_free_device_list", list, 1)
	var ls []string
	var found uintptr
	for _, v := range unsafe.Slice((*uintptr)(unsafe.Pointer(list)), int(n)) {
		var b desc
		if int32(d.f("libusb_get_device_descriptor", v, uintptr(unsafe.Pointer(&b)))) < 0 || b.Class == 9 {
			continue
		}
		if int32(d.f("libusb_open", v, uintptr(unsafe.Pointer(&d.handle)))) < 0 {
			continue
		}
		s := d.str(b.Serial)
		id := fmt.Sprintf("%04x:%04x", b.VID, b.PID)
		ls = append(ls, fmt.Sprintf("%s %s | %s | %s", d.str(b.Manufacturer), d.str(b.Product), id, s))
		if !scan && serial != "" && (strings.EqualFold(serial, s) || strings.EqualFold(serial, id)) {
			if found != 0 {
				d.f("libusb_close", d.handle)
				d.handle = 0
				d.f("libusb_close", found)
				return nil, ls, fmt.Errorf("Multiple devices match; use unique serial")
			}
			found = d.handle
		} else {
			d.f("libusb_close", d.handle)
		}
		d.handle = 0
	}
	if scan {
		return nil, ls, nil
	}
	if found == 0 {
		return nil, ls, fmt.Errorf("Select exact USB serial or VID:PID from Scan USB")
	}
	d.handle = found
	buf := make([]byte, 2)
	if _, e = d.transfer(0xc0, 51, 0, 0, buf); e != nil || int(buf[0])+256*int(buf[1]) < 2 {
		return nil, ls, fmt.Errorf("AOA 2.0 unavailable: %v", e)
	}
	for i, h := range []string{"05010906A101050719E029E71500250175019508810295017508810195057501050819012905910295017503910195067508150025650507190029658100C0", "05010902A1010901A1000509190129031500250195037501810295017505810105010930093109381581257F750895038106C0C0"} {
		if i == 1 && mode == inputKeyboard {
			break
		}
		if i == 1 && mode == inputTouch {
			h = touchDescriptor
		}
		b, _ := hex.DecodeString(h)
		id := i + 1
		if _, e = d.transfer(0x40, 54, id, len(b), nil); e != nil {
			return nil, ls, e
		}
		d.ids = append(d.ids, id)
		if _, e = d.transfer(0x40, 56, id, 0, b); e != nil {
			return nil, ls, e
		}
	}
	ok = true
	return d, ls, nil
}
