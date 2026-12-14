// Package filecopy escribe archivos de forma segura: nunca deja un destino a medias.
package filecopy

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Safe copia srcPath a dstPath de forma atómica. Conserva la fecha de
// modificación y los permisos del origen.
func Safe(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	return WriteAtomic(dstPath, in, info.ModTime(), info.Mode().Perm())
}

// WriteAtomic escribe en dstPath lo que lea de r. Primero escribe en un
// fichero temporal del mismo directorio y lo renombra al final, así que dstPath
// o conserva su contenido anterior o tiene el nuevo completo; nunca a medias.
// Crea los directorios que falten. Si modTime no es cero, lo fija como fecha de
// modificación; si perm no es cero (y no es Windows), lo fija como permisos.
func WriteAtomic(dstPath string, r io.Reader, modTime time.Time, perm fs.FileMode) (err error) {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".syncer-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			os.Remove(tmpName)
		}
	}()

	if _, err = io.Copy(tmp, r); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if perm != 0 && runtime.GOOS != "windows" {
		if err = os.Chmod(tmpName, perm); err != nil {
			return err
		}
	}
	if !modTime.IsZero() {
		if err = os.Chtimes(tmpName, modTime, modTime); err != nil {
			return err
		}
	}
	return os.Rename(tmpName, dstPath)
}
