//go:build windows

package instance

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

var errAlreadyExists = syscall.Errno(183) // ERROR_ALREADY_EXISTS

// Acquire usa un mutex con nombre, propio de la sesión del usuario.
func Acquire(name string) (func(), error) {
	p, err := windows.UTF16PtrFromString(`Local\syncer-` + name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		if errors.Is(err, errAlreadyExists) {
			return nil, ErrAlreadyRunning
		}
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}
