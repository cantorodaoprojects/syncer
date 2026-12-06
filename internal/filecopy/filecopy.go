// Package filecopy copia archivos de forma segura: nunca deja un destino a medias.
package filecopy

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// Safe copia srcPath a dstPath escribiendo primero en un fichero temporal
// del mismo directorio y renombrándolo al final. Conserva la fecha de
// modificación del origen, que usamos después para detectar cambios.
func Safe(srcPath, dstPath string) (err error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}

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

	if _, err = io.Copy(tmp, in); err != nil {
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
	if runtime.GOOS != "windows" {
		if err = os.Chmod(tmpName, info.Mode().Perm()); err != nil {
			return err
		}
	}
	if err = os.Chtimes(tmpName, info.ModTime(), info.ModTime()); err != nil {
		return err
	}
	return os.Rename(tmpName, dstPath)
}
