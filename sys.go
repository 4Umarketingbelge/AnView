//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32      = syscall.NewLazyDLL("advapi32.dll")
	pRegCreate    = advapi32.NewProc("RegCreateKeyExW")
	pRegSet       = advapi32.NewProc("RegSetValueExW")
	pRegDelete    = advapi32.NewProc("RegDeleteValueW")
	pCreateMutex  = kernel32.NewProc("CreateMutexW")
	pShellExecute = shell32.NewProc("ShellExecuteW")
)

// Возвращает true, если мьютекс создан нами (AnView ещё не запущен).
func acquireMutex(name string) bool {
	h, _, e := pCreateMutex.Call(0, 0, up(name))
	if h == 0 {
		return false
	}
	if e == syscall.ERROR_ALREADY_EXISTS {
		_ = syscall.CloseHandle(syscall.Handle(h))
		return false
	}
	return true
}

func elevated() bool {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer t.Close()
	var on, n uint32
	err = syscall.GetTokenInformation(t, 20, (*byte)(unsafe.Pointer(&on)), 4, &n)
	return err == nil && on != 0
}

func runAsAdmin(exe, args string) bool {
	r, _, _ := pShellExecute.Call(hwnd, up("runas"), up(exe), up(args), 0, 1)
	return r > 32
}

func regGet(path, name string) string {
	var k syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, u(path), 0, syscall.KEY_READ, &k) != nil {
		return ""
	}
	defer syscall.RegCloseKey(k)
	buf := make([]uint16, 1024)
	n, typ := uint32(len(buf)*2-2), uint32(0)
	if syscall.RegQueryValueEx(k, u(name), nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	return strings.TrimRight(syscall.UTF16ToString(buf), "\x00")
}

func regSet(path, name, val string) {
	var k syscall.Handle
	r, _, _ := pRegCreate.Call(uintptr(syscall.HKEY_CURRENT_USER), up(path), 0, 0, 0, 2, 0, uintptr(unsafe.Pointer(&k)), 0)
	if r != 0 {
		return
	}
	defer syscall.RegCloseKey(k)
	if val == "" {
		pRegDelete.Call(uintptr(k), up(name))
		return
	}
	b, _ := syscall.UTF16FromString(val)
	pRegSet.Call(uintptr(k), up(name), 0, 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)*2))
}
