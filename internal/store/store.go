// Package store define la interfaz con la que el motor habla con "un lado" de
// la sincronización: hoy una carpeta local; mañana un servidor WebDAV u otro.
// El motor no sabe nada de discos ni de redes: solo usa un Store.
//
// Contrato (lo comprueba storetest.Run, que debe superar cualquier
// implementación):
//   - Las rutas son relativas a la raíz del almacén, con "/" como separador, sin
//     "." ni ".." ni "/" inicial o final (las que no cumplan dan error).
//   - Las operaciones respetan la cancelación de ctx.
//   - Lo que no existe da un error que cumple errors.Is(err, fs.ErrNotExist).
package store

import (
	"context"
	"io"

	"syncer/internal/scan"
)

// Entry describe un archivo o carpeta del almacén.
type Entry = scan.Entry

// IgnoreFunc decide si una ruta se excluye del listado (y, si es una carpeta,
// todo su contenido).
type IgnoreFunc = scan.IgnoreFunc

// Capabilities describe lo que un almacén sabe hacer, para que el motor se
// adapte en vez de tener casos especiales por proveedor.
type Capabilities struct {
	// PreservesModTime: Put conserva la fecha de modificación indicada.
	PreservesModTime bool
	// AtomicPut: una escritura nunca deja un archivo a medias.
	AtomicPut bool
	// Versions: Entry.Version identifica de forma fiable cada versión de un
	// archivo (por ejemplo, un ETag) y sirve para detectar cambios.
	Versions bool
}

// Store es un árbol de carpetas y archivos.
type Store interface {
	// Name describe el almacén en los logs (p. ej. su ruta).
	Name() string

	// Capabilities informa de lo que sabe hacer.
	Capabilities() Capabilities

	// EnsureRoot crea la raíz del almacén si no existe. Es idempotente.
	EnsureRoot(ctx context.Context) error

	// List devuelve todo el contenido, indexado por ruta relativa. Si la raíz
	// no existe, el error cumple errors.Is(err, fs.ErrNotExist). Los ficheros
	// temporales internos del almacén no aparecen.
	List(ctx context.Context, ignore IgnoreFunc) (map[string]Entry, error)

	// Open abre un archivo para leerlo y devuelve los metadatos del archivo
	// que realmente se está leyendo.
	Open(ctx context.Context, path string) (io.ReadCloser, Entry, error)

	// Put escribe un archivo con el contenido de r, creando las carpetas que
	// falten y sustituyendo el que hubiera. meta aporta la fecha (y, si
	// procede, los permisos). Devuelve los metadatos resultantes.
	Put(ctx context.Context, path string, r io.Reader, meta Entry) (Entry, error)

	// Mkdir crea una carpeta y las que falten por encima. Es idempotente.
	Mkdir(ctx context.Context, path string) error

	// Delete borra un archivo o una carpeta vacía. Si no existe, no es un error.
	Delete(ctx context.Context, path string) error
}
