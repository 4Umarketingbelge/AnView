//go:build windows

package main

import (
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	pGetDC            = user32.NewProc("GetDC")
	pReleaseDC        = user32.NewProc("ReleaseDC")
	pEnumMon          = user32.NewProc("EnumDisplayMonitors")
	pGetMonInfo       = user32.NewProc("GetMonitorInfoW")
	pSendInput        = user32.NewProc("SendInput")
	pGetCursorInfo    = user32.NewProc("GetCursorInfo")
	pSetCursorPos     = user32.NewProc("SetCursorPos")
	pGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	pLoadCursor       = user32.NewProc("LoadCursorW")
	pMapVK            = user32.NewProc("MapVirtualKeyW")

	pCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pDeleteDC           = gdi32.NewProc("DeleteDC")
	pBitBlt             = gdi32.NewProc("BitBlt")
	pStretchBlt         = gdi32.NewProc("StretchBlt")
	pSetStretchMode     = gdi32.NewProc("SetStretchBltMode")
	pSetBrushOrg        = gdi32.NewProc("SetBrushOrgEx")
)

type rect struct{ L, T, R, B int32 }

func (r rect) w() int32 { return r.R - r.L }
func (r rect) h() int32 { return r.B - r.T }

type monInfo struct {
	size      uint32
	mon, work rect
	flags     uint32
}

var (
	monMu     sync.Mutex
	monCache  []rect
	monAt     time.Time
	monTmp    []rect
	monEnumCB = syscall.NewCallback(func(hm, dc, r, l uintptr) uintptr {
		mi := monInfo{size: uint32(unsafe.Sizeof(monInfo{}))}
		if ok, _, _ := pGetMonInfo.Call(hm, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			if mi.flags&1 != 0 { // основной экран всегда первый
				monTmp = append([]rect{mi.mon}, monTmp...)
			} else {
				monTmp = append(monTmp, mi.mon)
			}
		}
		return 1
	})
)

func monitors() []rect {
	monMu.Lock()
	defer monMu.Unlock()
	if time.Since(monAt) > time.Second {
		monTmp = nil
		pEnumMon.Call(0, 0, monEnumCB, 0)
		if len(monTmp) > 0 {
			monCache = monTmp
		}
		monAt = time.Now()
	}
	return monCache
}

// ---- захват экрана ----

type bmiHeader struct {
	size          uint32
	w, h          int32
	planes, bits  uint16
	comp, imgSize uint32
	xp, yp        int32
	used, imp     uint32
	colors        [4]uint32
}

type grabber struct {
	dc, bmp, old uintptr
	bits         unsafe.Pointer
	w, h         int
}

func (g *grabber) close() {
	if g.dc != 0 {
		pSelectObject.Call(g.dc, g.old)
		pDeleteObject.Call(g.bmp)
		pDeleteDC.Call(g.dc)
		g.dc = 0
	}
}

func (g *grabber) grab(m rect, w, h int) ([]byte, bool) {
	scr, _, _ := pGetDC.Call(0)
	if scr == 0 {
		return nil, false
	}
	defer pReleaseDC.Call(0, scr)
	if g.dc == 0 || g.w != w || g.h != h {
		g.close()
		dc, _, _ := pCreateCompatibleDC.Call(scr)
		bi := bmiHeader{size: 40, w: int32(w), h: -int32(h), planes: 1, bits: 32}
		var bits unsafe.Pointer
		bmp, _, _ := pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
		if bmp == 0 || bits == nil {
			pDeleteDC.Call(dc)
			return nil, false
		}
		g.old, _, _ = pSelectObject.Call(dc, bmp)
		g.dc, g.bmp, g.bits, g.w, g.h = dc, bmp, bits, w, h
		pSetStretchMode.Call(dc, 4) // HALFTONE
		pSetBrushOrg.Call(dc, 0, 0, 0)
	}
	const srccopy = 0x00CC0020
	var ok uintptr
	if int(m.w()) == w && int(m.h()) == h {
		ok, _, _ = pBitBlt.Call(g.dc, 0, 0, uintptr(w), uintptr(h), scr, uintptr(m.L), uintptr(m.T), srccopy)
	} else {
		ok, _, _ = pStretchBlt.Call(g.dc, 0, 0, uintptr(w), uintptr(h), scr, uintptr(m.L), uintptr(m.T), uintptr(m.w()), uintptr(m.h()), srccopy)
	}
	if ok == 0 {
		return nil, false
	}
	gdi32.NewProc("GdiFlush").Call()
	return unsafe.Slice((*byte)(g.bits), w*h*4), true
}

// ---- ввод ----

type mouseInput struct {
	typ, _  uint32
	dx, dy  int32
	data    int32
	flags   uint32
	time, _ uint32
	extra   uintptr
}

type keyInput struct {
	typ, _   uint32
	vk, scan uint16
	flags    uint32
	time, _  uint32
	extra    uintptr
	_        uint64
}

func sendMouse(dx, dy, data int32, flags uint32) {
	in := mouseInput{dx: dx, dy: dy, data: data, flags: flags}
	pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

func mouseRel(dx, dy int32) { sendMouse(dx, dy, 0, 0x0001) }

// Абсолютный перенос через SendInput, чтобы его видели и обычные окна, и игры.
func setCursor(x, y int32) {
	pSetCursorPos.Call(uintptr(x), uintptr(y))
	gm := func(i uintptr) int32 { v, _, _ := pGetSystemMetrics.Call(i); return int32(v) }
	vx, vy, vw, vh := gm(76), gm(77), gm(78), gm(79)
	if vw < 2 || vh < 2 {
		return
	}
	nx := (int64(x-vx)*65536 + int64(vw)/2) / int64(vw)
	ny := (int64(y-vy)*65536 + int64(vh)/2) / int64(vh)
	sendMouse(int32(nx), int32(ny), 0, 0x0001|0x8000|0x4000)
	pSetCursorPos.Call(uintptr(x), uintptr(y))
}

func mouseButton(b int, down bool) {
	f := [3][2]uint32{{0x0002, 0x0004}, {0x0008, 0x0010}, {0x0020, 0x0040}}[b]
	if sw, _, _ := pGetSystemMetrics.Call(23); sw != 0 && b < 2 { // кнопки мыши в Windows поменяны местами
		f = [2][2]uint32{{0x0008, 0x0010}, {0x0002, 0x0004}}[b]
	}
	if down {
		sendMouse(0, 0, 0, f[0])
	} else {
		sendMouse(0, 0, 0, f[1])
	}
}

func mouseWheel(x, y int32) {
	if y != 0 {
		sendMouse(0, 0, y, 0x0800)
	}
	if x != 0 {
		sendMouse(0, 0, x, 0x1000)
	}
}

func keyVK(vk uint16, down bool) {
	sc, _, _ := pMapVK.Call(uintptr(vk), 0)
	var f uint32
	switch {
	case vk >= 0x21 && vk <= 0x28, vk == 0x2D, vk == 0x2E, vk == 0x5B, vk == 0x5C, vk == 0x5D, vk == 0xA3, vk == 0xA5, vk == 0x2C, vk >= 0xAD && vk <= 0xB3:
		f = 1
	}
	if !down {
		f |= 2
	}
	in := keyInput{typ: 1, vk: vk, scan: uint16(sc), flags: f}
	pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
}

// Символы уходят как Unicode: раскладка на ПК не важна.
func typeText(s string) {
	if len(s) > 8000 {
		return
	}
	for _, r := range s {
		switch r {
		case '\n':
			keyVK(0x0D, true)
			keyVK(0x0D, false)
			continue
		case '\t':
			keyVK(0x09, true)
			keyVK(0x09, false)
			continue
		case '\b':
			keyVK(0x08, true)
			keyVK(0x08, false)
			continue
		case '\r':
			continue
		}
		var in []keyInput
		us := utf16.Encode([]rune{r})
		for _, u := range us {
			in = append(in, keyInput{typ: 1, scan: u, flags: 4})
		}
		for _, u := range us {
			in = append(in, keyInput{typ: 1, scan: u, flags: 6})
		}
		pSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	}
}

type cursorInfo struct {
	size, flags uint32
	h           uintptr
	x, y        int32
}

var curOnce sync.Once
var curShapes map[uintptr]byte

// Форма: 0 скрыт, 1 стрелка, 2 текст, 3 рука, 4 ↔, 5 ↕, 6 ⤡, 7 ⤢, 8 ожидание.
func cursorState() (int32, int32, byte) {
	curOnce.Do(func() {
		curShapes = map[uintptr]byte{}
		for id, k := range map[uintptr]byte{32513: 2, 32649: 3, 32644: 4, 32645: 5, 32642: 6, 32643: 7, 32514: 8} {
			if h, _, _ := pLoadCursor.Call(0, id); h != 0 {
				curShapes[h] = k
			}
		}
	})
	ci := cursorInfo{size: uint32(unsafe.Sizeof(cursorInfo{}))}
	if ok, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok == 0 {
		return 0, 0, 0
	}
	if ci.flags&1 == 0 {
		return ci.x, ci.y, 0
	}
	if k, ok := curShapes[ci.h]; ok {
		return ci.x, ci.y, k
	}
	return ci.x, ci.y, 1
}
