//go:build windows

package watch

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
	windows.FILE_NOTIFY_CHANGE_DIR_NAME |
	windows.FILE_NOTIFY_CHANGE_ATTRIBUTES |
	windows.FILE_NOTIFY_CHANGE_SIZE |
	windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
	windows.FILE_NOTIFY_CHANGE_CREATION

// ERROR_NOTIFY_ENUM_DIR: el búfer del sistema se desbordó, así que hubo
// cambios que no se detallan. Para nosotros es una señal de cambio más.
var errNotifyEnumDir = syscall.Errno(1022)

// newSource abre la raíz y pide a Windows (ReadDirectoryChangesW) que avise de
// cambios en todo su árbol con un único manejador. No interpretamos el
// contenido de los avisos: cualquiera de ellos significa "vuelve a comparar".
func newSource(root string, logf func(format string, args ...any)) (*source, error) {
	p, err := windows.UTF16PtrFromString(filepath.Clean(root))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0)
	if err != nil {
		return nil, fmt.Errorf("abriendo %s para vigilarlo: %w", root, err)
	}

	ioEv, err := windows.CreateEvent(nil, 1, 0, nil) // se activa al completarse la lectura
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	stopEv, err := windows.CreateEvent(nil, 1, 0, nil) // se activa al pedir que pare
	if err != nil {
		windows.CloseHandle(ioEv)
		windows.CloseHandle(h)
		return nil, err
	}

	changes := make(chan struct{}, 1)
	errs := make(chan error, 4)
	done := make(chan struct{})

	go func() {
		defer close(done)
		defer close(changes)
		defer func() {
			windows.CloseHandle(ioEv)
			windows.CloseHandle(h)
		}()

		buf := make([]byte, 64*1024)
		fail := func(err error) {
			select {
			case errs <- err:
			default:
			}
		}

		for {
			ov := &windows.Overlapped{HEvent: ioEv}
			windows.ResetEvent(ioEv)
			if err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, notifyFilter, nil, ov, 0); err != nil {
				fail(fmt.Errorf("ReadDirectoryChangesW: %w", err))
				return
			}

			which, err := windows.WaitForMultipleObjects([]windows.Handle{ioEv, stopEv}, false, windows.INFINITE)
			stopping := err == nil && which == windows.WAIT_OBJECT_0+1
			if err != nil || stopping {
				// Cancelar la lectura pendiente y esperar a que termine antes
				// de liberar el búfer y los manejadores.
				var n uint32
				windows.CancelIoEx(h, ov)
				windows.GetOverlappedResult(h, ov, &n, true)
				if err != nil {
					fail(fmt.Errorf("esperando cambios: %w", err))
				}
				return
			}

			var n uint32
			if err := windows.GetOverlappedResult(h, ov, &n, false); err != nil && !errors.Is(err, errNotifyEnumDir) {
				fail(fmt.Errorf("leyendo cambios: %w", err))
				return
			}
			select {
			case changes <- struct{}{}:
			default: // ya hay una señal pendiente: se agrupan
			}
		}
	}()

	var once sync.Once
	return &source{
		changes: changes,
		errs:    errs,
		close: func() {
			once.Do(func() {
				windows.SetEvent(stopEv)
				<-done
				windows.CloseHandle(stopEv)
			})
		},
	}, nil
}
