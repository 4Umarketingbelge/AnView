//go:build windows

package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"rsc.io/qr"
)

var (
	pRegisterClass  = user32.NewProc("RegisterClassExW")
	pCreateWindow   = user32.NewProc("CreateWindowExW")
	pDefWindowProc  = user32.NewProc("DefWindowProcW")
	pGetMessage     = user32.NewProc("GetMessageW")
	pTranslate      = user32.NewProc("TranslateMessage")
	pDispatch       = user32.NewProc("DispatchMessageW")
	pPostMessage    = user32.NewProc("PostMessageW")
	pPostQuit       = user32.NewProc("PostQuitMessage")
	pShowWindow     = user32.NewProc("ShowWindow")
	pSetForeground  = user32.NewProc("SetForegroundWindow")
	pBeginPaint     = user32.NewProc("BeginPaint")
	pEndPaint       = user32.NewProc("EndPaint")
	pInvalidate     = user32.NewProc("InvalidateRect")
	pFillRect       = user32.NewProc("FillRect")
	pDrawText       = user32.NewProc("DrawTextW")
	pAdjustRect     = user32.NewProc("AdjustWindowRectEx")
	pLoadIcon       = user32.NewProc("LoadIconW")
	pSetCursor      = user32.NewProc("SetCursor")
	pCreateMenu     = user32.NewProc("CreatePopupMenu")
	pAppendMenu     = user32.NewProc("AppendMenuW")
	pTrackMenu      = user32.NewProc("TrackPopupMenu")
	pDestroyMenu    = user32.NewProc("DestroyMenu")
	pGetCursorPos   = user32.NewProc("GetCursorPos")
	pMessageBox     = user32.NewProc("MessageBoxW")
	pFindWindow     = user32.NewProc("FindWindowW")
	pRegisterMsg    = user32.NewProc("RegisterWindowMessageW")
	pSysParams      = user32.NewProc("SystemParametersInfoW")
	pSetTimer       = user32.NewProc("SetTimer")
	pDpiAware       = user32.NewProc("SetProcessDpiAwarenessContext")
	pDpiSystem      = user32.NewProc("GetDpiForSystem")
	pCreateSolid    = gdi32.NewProc("CreateSolidBrush")
	pCreateFont     = gdi32.NewProc("CreateFontW")
	pSetTextColor   = gdi32.NewProc("SetTextColor")
	pSetBkMode      = gdi32.NewProc("SetBkMode")
	pCreatePen      = gdi32.NewProc("CreatePen")
	pMoveTo         = gdi32.NewProc("MoveToEx")
	pLineTo         = gdi32.NewProc("LineTo")
	pRoundRect      = gdi32.NewProc("RoundRect")
	pGetStock       = gdi32.NewProc("GetStockObject")
	pCreateCompatBM = gdi32.NewProc("CreateCompatibleBitmap")
	pNotifyIcon     = shell32.NewProc("Shell_NotifyIconW")
	pExecState      = kernel32.NewProc("SetThreadExecutionState")
	pGetModule      = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmState  = 0x8001
	wmTray   = 0x8002
	wmReveal = 0x8003
	appTitle = "AnView"
	clsName  = "AnViewMainWindow"
	runKey   = `Software\Microsoft\Windows\CurrentVersion\Run`

	colBG    = 0x201813 // BGR
	colCard  = 0x30251E
	colHover = 0x3E3128
	colText  = 0xF5EFE9
	colDim   = 0xB3A498
	colAcc   = 0x4AB5FF
	colOK    = 0x8BD36B
)

func u(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

// Строки держим в карте: иначе сборщик мусора может освободить их до вызова WinAPI.
var (
	keepMu sync.Mutex
	keep   = map[string]*uint16{}
)

func up(s string) uintptr {
	keepMu.Lock()
	defer keepMu.Unlock()
	p, ok := keep[s]
	if !ok {
		p = u(s)
		keep[s] = p
	}
	return uintptr(unsafe.Pointer(p))
}

type point struct{ x, y int32 }

type wndClass struct {
	size, style            uint32
	proc                   uintptr
	clsExtra, wndExtra     int32
	inst, icon, cursor, bg uintptr
	menu, name             *uint16
	iconSm                 uintptr
}

type winMsg struct {
	hwnd   uintptr
	msg    uint32
	wp, lp uintptr
	time   uint32
	pt     point
	_      uint32
}

type paintStruct struct {
	hdc   uintptr
	erase int32
	rc    rect
	a, b  int32
	res   [32]byte
}

type notifyData struct {
	size             uint32
	hwnd             uintptr
	id, flags, cbMsg uint32
	icon             uintptr
	tip              [128]uint16
	state, stateMask uint32
	info             [256]uint16
	ver              uint32
	title            [64]uint16
	infoFlags        uint32
	guid             [16]byte
	balloon          uintptr
}

type button struct {
	id    int
	r     rect
	label string
	kind  int // 0 кнопка, 1 галочка
	on    bool
}

var (
	hwnd      uintptr
	hInst     uintptr
	hIcon     uintptr
	dpi       int32 = 96
	fonts     map[string]uintptr
	buttons   []button
	hover     = -1
	ipIdx     int
	ips       []string
	taskbarUp uint32
	srvErr    error
	lastName  string
)

func px(v int) int32 { return int32(v) * dpi / 96 }

func isAdmin() bool { return elevated() }

func notifyState() {
	if hwnd != 0 {
		pPostMessage.Call(hwnd, wmState, 0, 0)
	}
}

func fatal(s string) {
	pMessageBox.Call(0, up(s), up(appTitle), 0x10)
	os.Exit(1)
}

func hasArg(a string) bool {
	for _, x := range os.Args[1:] {
		if x == a {
			return true
		}
	}
	return false
}

func main() {
	runtime.LockOSThread()
	tries := 1
	if hasArg("-restart") {
		tries = 40
	}
	for i := 0; ; i++ {
		if acquireMutex("Local\\AnViewSingleInstance") {
			break
		}
		if i+1 >= tries {
			if w, _, _ := pFindWindow.Call(up(clsName), 0); w != 0 {
				pPostMessage.Call(w, wmReveal, 0, 0)
			}
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	if pDpiAware.Find() == nil {
		pDpiAware.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	}
	if pDpiSystem.Find() == nil {
		if d, _, _ := pDpiSystem.Call(); d >= 96 {
			dpi = int32(d)
		}
	}
	loadConfig()
	srvErr = startServer()
	if srvErr != nil {
		fatal("Не удалось открыть порт для подключения:\n" + srvErr.Error())
	}
	ips = localIPs()
	createWindow()
	applyAwake()
	addTray()
	if !hasArg("-tray") {
		pShowWindow.Call(hwnd, 5)
		pSetForeground.Call(hwnd)
	}
	var m winMsg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslate.Call(uintptr(unsafe.Pointer(&m)))
		pDispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
	if s := currentSession(); s != nil {
		s.stop()
		time.Sleep(150 * time.Millisecond)
	}
	tray(2, "", "")
}

func applyAwake() {
	f := uintptr(0x80000000)
	if cfg.KeepAwake {
		f |= 1 // не давать ПК уснуть; экран гаснет как обычно
	}
	pExecState.Call(f)
}

func font(size, weight int, face string) uintptr {
	h, _, _ := pCreateFont.Call(uintptr(-px(size)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, up(face))
	return h
}

func createWindow() {
	hInst, _, _ = pGetModule.Call(0)
	hIcon, _, _ = pLoadIcon.Call(hInst, 1)
	if hIcon == 0 {
		hIcon, _, _ = pLoadIcon.Call(0, 32512)
	}
	fonts = map[string]uintptr{
		"h":    font(22, 700, "Segoe UI"),
		"b":    font(14, 400, "Segoe UI"),
		"bb":   font(14, 600, "Segoe UI"),
		"s":    font(12, 400, "Segoe UI"),
		"code": font(17, 700, "Consolas"),
	}
	arrow, _, _ := pLoadCursor.Call(0, 32512)
	bg, _, _ := pCreateSolid.Call(colBG)
	wc := wndClass{proc: syscall.NewCallback(wndProc), inst: hInst, icon: hIcon, cursor: arrow, bg: bg, name: u(clsName)}
	wc.size = uint32(unsafe.Sizeof(wc))
	pRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
	t, _, _ := pRegisterMsg.Call(up("TaskbarCreated"))
	taskbarUp = uint32(t)
	const style = 0x00CA0000 // заголовок, меню, свернуть
	rc := rect{0, 0, px(300), px(540)}
	pAdjustRect.Call(uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	// Окошко встаёт в угол над треем.
	wa := rect{0, 0, 1280, 720}
	pSysParams.Call(0x30, 0, uintptr(unsafe.Pointer(&wa)), 0)
	x := max(wa.L, wa.R-rc.w()-px(12))
	y := max(wa.T, wa.B-rc.h()-px(12))
	layout()
	h, _, e := pCreateWindow.Call(0, up(clsName), up(appTitle), style, uintptr(x), uintptr(y), uintptr(rc.w()), uintptr(rc.h()), 0, 0, hInst, 0)
	if h == 0 {
		fatal("Не удалось создать окно: " + e.Error())
	}
	hwnd = h
	pSetTimer.Call(hwnd, 1, 5000, 0)
}

func layout() {
	bt := func(id, x, y, w, h int, label string) button {
		return button{id: id, r: rect{px(x), px(y), px(x + w), px(y + h)}, label: label}
	}
	buttons = nil
	if currentSession() != nil {
		buttons = append(buttons, bt(1, 16, 392, 268, 34, "Отключить телефон"))
	} else if len(ips) > 1 {
		buttons = append(buttons, bt(2, 16, 392, 130, 34, "Другой адрес"), bt(3, 154, 392, 130, 34, "Сменить код"))
	} else {
		buttons = append(buttons, bt(3, 16, 392, 268, 34, "Сменить код"))
	}
	c1 := bt(4, 16, 434, 268, 26, "Запускать вместе с Windows")
	c1.kind, c1.on = 1, autostart()
	c2 := bt(5, 16, 460, 268, 26, "Не давать ПК засыпать")
	c2.kind, c2.on = 1, cfg.KeepAwake
	buttons = append(buttons, c1, c2)
	if !isAdmin() {
		buttons = append(buttons, bt(6, 16, 494, 268, 34, "Запустить от администратора"))
	}
}

func pageURL() string {
	if len(ips) == 0 {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", ips[ipIdx%len(ips)], listenPort)
}

func text(dc uintptr, s, f string, col uintptr, r rect, fl uintptr) {
	pSelectObject.Call(dc, fonts[f])
	pSetTextColor.Call(dc, col)
	b, _ := syscall.UTF16FromString(s)
	pDrawText.Call(dc, uintptr(unsafe.Pointer(&b[0])), ^uintptr(0), uintptr(unsafe.Pointer(&r)), fl)
}

func box(dc uintptr, r rect, col uintptr, rad int) {
	br, _, _ := pCreateSolid.Call(col)
	np, _, _ := pGetStock.Call(8)
	ob, _, _ := pSelectObject.Call(dc, br)
	op, _, _ := pSelectObject.Call(dc, np)
	pRoundRect.Call(dc, uintptr(r.L), uintptr(r.T), uintptr(r.R+1), uintptr(r.B+1), uintptr(px(rad)), uintptr(px(rad)))
	pSelectObject.Call(dc, ob)
	pSelectObject.Call(dc, op)
	pDeleteObject.Call(br)
}

func fill(dc uintptr, r rect, col uintptr) {
	br, _, _ := pCreateSolid.Call(col)
	pFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), br)
	pDeleteObject.Call(br)
}

func rc(x, y, w, h int) rect { return rect{px(x), px(y), px(x + w), px(y + h)} }

func paint() {
	var ps paintStruct
	out, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	W, H := px(300), px(540)
	dc, _, _ := pCreateCompatibleDC.Call(out)
	bm, _, _ := pCreateCompatBM.Call(out, uintptr(W), uintptr(H))
	old, _, _ := pSelectObject.Call(dc, bm)
	defer func() {
		pBitBlt.Call(out, 0, 0, uintptr(W), uintptr(H), dc, 0, 0, 0x00CC0020)
		pSelectObject.Call(dc, old)
		pDeleteObject.Call(bm)
		pDeleteDC.Call(dc)
	}()
	fill(dc, rect{0, 0, W, H}, colBG)
	pSetBkMode.Call(dc, 1)
	const center, left = 1, 0
	const vmid, wrap, one, ellip = 4, 0x10, 0x20, 0x8000

	text(dc, "AnView", "h", colText, rc(16, 10, 268, 30), left|one)
	if s := currentSession(); s != nil {
		text(dc, "Подключён: "+s.name, "bb", colOK, rc(16, 42, 268, 20), left|one|ellip)
	} else {
		text(dc, "Наведи камеру телефона на QR-код", "b", colDim, rc(16, 42, 268, 20), left|one)
	}
	box(dc, rc(40, 70, 220, 220), 0xFFFFFF, 16)
	if url := pageURL(); url == "" {
		text(dc, "Нет подключения к сети.\nПодключи ПК к Wi-Fi или роутеру.", "b", 0x303030, rc(48, 150, 204, 80), center|wrap)
	} else if code, err := qr.Encode(url+"/#k="+currentCode(), qr.M); err == nil {
		n := int32(code.Size)
		cell := px(200) / n
		ox, oy := px(150)-cell*n/2, px(180)-cell*n/2
		for y := int32(0); y < n; y++ {
			for x := int32(0); x < n; x++ {
				if code.Black(int(x), int(y)) {
					fill(dc, rect{ox + x*cell, oy + y*cell, ox + (x+1)*cell, oy + (y+1)*cell}, 0x201813)
				}
			}
		}
	}
	text(dc, strings.TrimPrefix(pageURL(), "http://"), "bb", colText, rc(16, 296, 268, 20), center|one)
	text(dc, prettyCode(currentCode()), "code", colAcc, rc(8, 318, 284, 24), center|one)
	text(dc, "Телефон и ПК должны быть в одной сети.\nКод никому не показывай.", "s", colDim, rc(8, 346, 284, 36), center|wrap)
	for i, b := range buttons {
		if b.kind == 1 {
			t := (b.r.T + b.r.B) / 2
			q := px(9)
			c := rect{b.r.L, t - q, b.r.L + 2*q, t + q}
			col := uintptr(colHover)
			if b.on {
				col = colAcc
			}
			box(dc, c, col, 6)
			if b.on {
				pen, _, _ := pCreatePen.Call(0, uintptr(px(2)), colBG)
				op, _, _ := pSelectObject.Call(dc, pen)
				pMoveTo.Call(dc, uintptr(c.L+px(4)), uintptr(c.T+px(9)), 0)
				pLineTo.Call(dc, uintptr(c.L+px(8)), uintptr(c.T+px(13)))
				pLineTo.Call(dc, uintptr(c.L+px(14)), uintptr(c.T+px(5)))
				pSelectObject.Call(dc, op)
				pDeleteObject.Call(pen)
			}
			r := b.r
			r.L += px(28)
			text(dc, b.label, "b", colText, r, left|vmid|one)
			continue
		}
		col := uintptr(colCard)
		if i == hover {
			col = colHover
		}
		box(dc, b.r, col, 12)
		text(dc, b.label, "bb", colText, b.r, center|vmid|one)
	}
}

func hit(lp uintptr) int {
	x, y := int32(int16(lp)), int32(int16(lp>>16))
	for i, b := range buttons {
		if x >= b.r.L && x < b.r.R && y >= b.r.T && y < b.r.B {
			return i
		}
	}
	return -1
}

func redraw() { layout(); pInvalidate.Call(hwnd, 0, 0) }

func click(id int) {
	switch id {
	case 1:
		if s := currentSession(); s != nil {
			s.kick("pc")
		}
	case 2:
		ipIdx++
	case 3:
		r, _, _ := pMessageBox.Call(hwnd, up("Сменить код? Все ранее подключённые телефоны потеряют доступ, их нужно будет подключить заново."), up(appTitle), 0x24)
		if r != 6 {
			return
		}
		cfgMu.Lock()
		cfg.Code = newCode()
		saveConfig()
		cfgMu.Unlock()
		if s := currentSession(); s != nil {
			s.kick("pc")
		}
	case 4:
		setAutostart(!autostart())
	case 5:
		cfgMu.Lock()
		cfg.KeepAwake = !cfg.KeepAwake
		saveConfig()
		cfgMu.Unlock()
		applyAwake()
	case 6:
		exe, _ := os.Executable()
		if runAsAdmin(exe, "-restart") {
			pPostQuit.Call(0)
		}
	}
	redraw()
}

func autostart() bool {
	exe, _ := os.Executable()
	return strings.Contains(strings.ToLower(regGet(runKey, appTitle)), strings.ToLower(exe))
}

func setAutostart(on bool) {
	v := ""
	if on {
		exe, _ := os.Executable()
		v = `"` + exe + `" -tray`
	}
	regSet(runKey, appTitle, v)
}

func tray(op uintptr, title, info string) {
	nd := notifyData{hwnd: hwnd, id: 1, flags: 1 | 2 | 4, cbMsg: wmTray, icon: hIcon}
	nd.size = uint32(unsafe.Sizeof(nd))
	tip := "AnView: ждёт подключения"
	if s := currentSession(); s != nil {
		tip = "AnView: подключён " + s.name
	}
	copy(nd.tip[:127], syscall.StringToUTF16(tip))
	if info != "" {
		nd.flags |= 0x10
		nd.infoFlags = 1
		copy(nd.title[:63], syscall.StringToUTF16(title))
		copy(nd.info[:255], syscall.StringToUTF16(info))
	}
	pNotifyIcon.Call(op, uintptr(unsafe.Pointer(&nd)))
}

func addTray() { tray(0, "", "") }

func trayMenu() {
	m, _, _ := pCreateMenu.Call()
	pAppendMenu.Call(m, 0, 10, up("Открыть AnView"))
	if currentSession() != nil {
		pAppendMenu.Call(m, 0, 11, up("Отключить телефон"))
	}
	pAppendMenu.Call(m, 0x800, 0, 0)
	pAppendMenu.Call(m, 0, 12, up("Выход"))
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	pSetForeground.Call(hwnd)
	r, _, _ := pTrackMenu.Call(m, 0x100|2, uintptr(p.x), uintptr(p.y), 0, hwnd, 0)
	pDestroyMenu.Call(m)
	switch r {
	case 10:
		reveal()
	case 11:
		click(1)
	case 12:
		pPostQuit.Call(0)
	}
}

func reveal() {
	ips = localIPs()
	redraw()
	pShowWindow.Call(hwnd, 9)
	pSetForeground.Call(hwnd)
}

func wndProc(h, m, wp, lp uintptr) uintptr {
	switch uint32(m) {
	case 0x000F: // WM_PAINT
		paint()
		return 0
	case 0x0014: // WM_ERASEBKGND
		return 1
	case 0x0200: // WM_MOUSEMOVE
		if n := hit(lp); n != hover {
			hover = n
			pInvalidate.Call(h, 0, 0)
		}
		return 0
	case 0x0202: // WM_LBUTTONUP
		if n := hit(lp); n >= 0 {
			click(buttons[n].id)
		}
		return 0
	case 0x0113: // WM_TIMER: сеть могла смениться
		n := localIPs()
		if strings.Join(n, " ") != strings.Join(ips, " ") {
			ips, ipIdx = n, 0
			redraw()
		}
		return 0
	case 0x0010: // WM_CLOSE: прячемся в трей, но честно говорим об этом
		pShowWindow.Call(h, 0)
		if !cfg.TrayHint {
			cfg.TrayHint = true
			saveConfig()
			tray(1, "AnView продолжает работать", "Значок возле часов. Чтобы закрыть совсем, нажми на него правой кнопкой и выбери «Выход».")
		}
		return 0
	case wmReveal:
		reveal()
		return 0
	case wmState:
		s := currentSession()
		if s != nil && lastName == "" {
			lastName = s.name
			tray(1, "Телефон подключён", s.name+" управляет этим ПК")
		} else {
			if s == nil {
				lastName = ""
			}
			tray(1, "", "")
		}
		redraw()
		return 0
	case wmTray:
		switch uint32(lp) & 0xFFFF {
		case 0x0202:
			reveal()
		case 0x0205:
			trayMenu()
		}
		return 0
	}
	if taskbarUp != 0 && uint32(m) == taskbarUp {
		addTray()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(h, m, wp, lp)
	return r
}
