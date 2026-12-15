// Package logfile escribe el log de la aplicación en un fichero con rotación
// por tamaño, usando solo la biblioteca estándar.
package logfile

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// DefaultPath es la ubicación estándar del log: %LocalAppData%\syncer\syncer.log
// en Windows, ~/.cache/syncer/syncer.log en Linux.
func DefaultPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "syncer", "syncer.log"), nil
}

// Writer es un io.Writer que rota el fichero al superar maxBytes: el actual
// pasa a path.1, el anterior path.1 a path.2, etc., conservando "keep" copias.
type Writer struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	keep     int
	f        *os.File
	size     int64
	bom      bool // los ficheros nuevos empiezan por la marca UTF-8
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Open abre (o crea) el fichero de log, añadiendo al final si ya existe.
func Open(path string, maxBytes int64, keep int) (*Writer, error) {
	return open(path, maxBytes, keep, false)
}

// OpenUTF8BOM es como Open, pero cada fichero nuevo empieza por la marca de orden
// de bytes de UTF-8. Así PowerShell 5 y el Bloc de notas muestran bien las tildes.
func OpenUTF8BOM(path string, maxBytes int64, keep int) (*Writer, error) {
	return open(path, maxBytes, keep, true)
}

func open(path string, maxBytes int64, keep int, bom bool) (*Writer, error) {
	if maxBytes <= 0 || keep < 1 {
		return nil, fmt.Errorf("parámetros de rotación no válidos (maxBytes=%d, keep=%d)", maxBytes, keep)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	w := &Writer{path: path, maxBytes: maxBytes, keep: keep, bom: bom}
	if err := w.openFile(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) openFile() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	w.f = f
	w.size = info.Size()
	if w.size == 0 && w.bom {
		n, err := f.Write(utf8BOM)
		w.size = int64(n)
		if err != nil {
			f.Close()
			w.f = nil
			return err
		}
	}
	return nil
}

// Write implementa io.Writer. Cada llamada se escribe entera en el mismo
// fichero: una línea nunca queda partida entre dos ficheros.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.f == nil {
		return 0, os.ErrClosed
	}
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) rotate() error {
	w.f.Close()
	w.f = nil

	os.Remove(w.path + "." + strconv.Itoa(w.keep))
	for i := w.keep - 1; i >= 1; i-- {
		os.Rename(w.path+"."+strconv.Itoa(i), w.path+"."+strconv.Itoa(i+1))
	}
	renameErr := os.Rename(w.path, w.path+".1")

	if err := w.openFile(); err != nil {
		return err
	}
	if renameErr != nil {
		// No se pudo rotar (p. ej. el fichero está abierto en otro programa):
		// seguimos escribiendo y lo reintentaremos más adelante.
		w.size = 0
	}
	return nil
}

// Close cierra el fichero.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// NewLogf devuelve una función de log con el formato de syncer que antepone
// la fecha y hora a cada línea y la escribe de una sola vez en w.
func NewLogf(w io.Writer) func(format string, args ...any) {
	return func(format string, args ...any) {
		line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
		w.Write([]byte(line))
	}
}
