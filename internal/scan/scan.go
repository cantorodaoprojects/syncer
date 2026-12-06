// Package scan recorre un directorio y devuelve un inventario de su contenido.
package scan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Entry describe un archivo o directorio dentro del árbol escaneado.
type Entry struct {
	Size    int64
	ModTime time.Time
	IsDir   bool
}

// isTempFile detecta los ficheros temporales que crea filecopy.Safe
// para que nunca se traten como contenido real.
func isTempFile(name string) bool {
	return strings.HasPrefix(name, ".syncer-") && strings.HasSuffix(name, ".tmp")
}

// Dir devuelve un mapa ruta relativa (con "/" como separador) -> Entry.
// Solo incluye archivos regulares y directorios: se ignoran enlaces
// simbólicos y otros ficheros especiales.
func Dir(root string) (map[string]Entry, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s no es un directorio", root)
	}

	result := make(map[string]Entry)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if !d.IsDir() && isTempFile(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(rel)] = Entry{
			Size:    info.Size(),
			ModTime: info.ModTime(),
			IsDir:   info.IsDir(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
