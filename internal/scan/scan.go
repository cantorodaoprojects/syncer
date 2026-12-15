// Package scan recorre un directorio y devuelve un inventario de su contenido.
package scan

import (
	"errors"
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
	Mode    fs.FileMode // permisos (solo almacenes locales; 0 si no aplica)
	Version string      // identificador de versión del almacén (p. ej. un ETag); vacío en carpetas locales
}

// ReservedDir es la carpeta que syncer usa para sus propios datos (papelera,
// versiones) en la raíz de cada almacén. Los almacenes nunca la incluyen en el
// listado normal, así que ni se sincroniza ni se borra.
const ReservedDir = ".syncer"

// IgnoreFunc decide si una ruta relativa (con "/" como separador) se excluye
// del inventario. Si devuelve true para un directorio, se omite todo su contenido.
type IgnoreFunc func(rel string, isDir bool) bool

// isTempFile detecta los ficheros temporales que crea filecopy.Safe
// para que nunca se traten como contenido real.
func isTempFile(name string) bool {
	return strings.HasPrefix(name, ".syncer-") && strings.HasSuffix(name, ".tmp")
}

// Dir devuelve un mapa ruta relativa (con "/" como separador) -> Entry.
// Solo incluye archivos regulares y directorios: se ignoran enlaces
// simbólicos y otros ficheros especiales.
func Dir(root string) (map[string]Entry, error) {
	return DirWithIgnore(root, nil)
}

// DirWithIgnore es como Dir pero excluye lo que indique ignore (puede ser nil).
func DirWithIgnore(root string, ignore IgnoreFunc) (map[string]Entry, error) {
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
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if ignore != nil && ignore(rel, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // desapareció mientras recorríamos (p. ej. un temporal)
			}
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}
		result[rel] = Entry{
			Size:    info.Size(),
			ModTime: info.ModTime(),
			IsDir:   info.IsDir(),
			Mode:    info.Mode().Perm(),
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
