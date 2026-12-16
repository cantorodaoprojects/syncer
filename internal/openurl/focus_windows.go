//go:build windows

package openurl

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows         = user32.NewProc("EnumWindows")
	procGetWindowTextW      = user32.NewProc("GetWindowTextW")
	procGetClassNameW       = user32.NewProc("GetClassNameW")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procIsIconic            = user32.NewProc("IsIconic")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")

	// El callback de EnumWindows se crea una sola vez (Windows limita cuántos se
	// pueden crear por proceso) y comparte estos datos mediante un candado.
	enumMu     sync.Mutex
	enumPrefix string
	enumFound  uintptr
	enumCb     = syscall.NewCallback(enumProc)
)

// windowString lee un texto de una ventana con GetWindowTextW o GetClassNameW.
func windowString(proc *windows.LazyProc, hwnd uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := proc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

// enumProc se llama por cada ventana de nivel superior; devuelve 1 para seguir
// buscando y 0 para parar.
func enumProc(hwnd, _ uintptr) uintptr {
	if visible, _, _ := procIsWindowVisible.Call(hwnd); visible == 0 {
		return 1
	}
	// Edge, Chrome y demás navegadores basados en Chromium.
	if windowString(procGetClassNameW, hwnd) != "Chrome_WidgetWin_1" {
		return 1
	}
	if !strings.HasPrefix(windowString(procGetWindowTextW, hwnd), enumPrefix) {
		return 1
	}
	enumFound = hwnd
	return 0
}

func focus(prefix string) bool {
	enumMu.Lock()
	enumPrefix, enumFound = prefix, 0
	procEnumWindows.Call(enumCb, 0)
	found := enumFound
	enumMu.Unlock()

	if found == 0 {
		return false
	}
	if iconic, _, _ := procIsIconic.Call(found); iconic != 0 {
		procShowWindow.Call(found, 9) // SW_RESTORE
	}
	procSetForegroundWindow.Call(found)
	return true
}
