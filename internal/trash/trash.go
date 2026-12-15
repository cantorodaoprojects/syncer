// Package trash es la papelera de sincronización: antes de borrar o sobrescribir
// un archivo en un almacén, syncer lo mueve a una carpeta reservada de ese mismo
// almacén, de donde se puede restaurar. Funciona sobre cualquier store.Store que
// implemente Move, así que sirve igual para carpetas locales y para la nube.
//
// Disposición dentro del almacén:
//
//	.syncer/papelera/AAAAMMDD-HHMMSS/<ruta original>   archivos borrados
//	.syncer/versiones/AAAAMMDD-HHMMSS/<ruta original>  versiones anteriores de archivos sobrescritos
//
// La fecha de la carpeta (en UTC) es cuándo se movió. Si dos entradas de la misma
// ruta coinciden en el mismo segundo, la segunda lleva un sufijo "-2", "-3"...
package trash

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"syncer/internal/scan"
	"syncer/internal/store"
)

// Tipos de entrada.
const (
	KindDeleted  = "papelera"  // archivos que se borraron
	KindVersions = "versiones" // versiones anteriores de archivos sobrescritos
)

const stampLayout = "20060102-150405"

var kinds = []string{KindDeleted, KindVersions}

// Item es un archivo guardado en la papelera.
type Item struct {
	ID      string    `json:"id"`      // ruta dentro de .syncer, p. ej. "papelera/20261214-103000/docs/a.txt"
	Kind    string    `json:"kind"`    // KindDeleted o KindVersions
	Path    string    `json:"path"`    // ruta original
	Deleted time.Time `json:"deleted"` // cuándo se movió a la papelera (UTC)
	Size    int64     `json:"size"`
}

func (it Item) storePath() string { return scan.ReservedDir + "/" + it.ID }

// Policy limita lo que se conserva. Cero significa «sin límite».
type Policy struct {
	MaxAge   time.Duration
	MaxBytes int64
}

// Move envía el archivo p a la papelera de s y devuelve su nueva ruta. Si no se
// puede guardar, devuelve error y el archivo se queda donde estaba.
func Move(ctx context.Context, s store.Store, kind, p string, now time.Time) (string, error) {
	if kind != KindDeleted && kind != KindVersions {
		return "", fmt.Errorf("tipo de papelera desconocido: %q", kind)
	}
	base := now.UTC().Format(stampLayout)
	for n := 1; n < 1000; n++ {
		stamp := base
		if n > 1 {
			stamp = fmt.Sprintf("%s-%d", base, n)
		}
		dest := scan.ReservedDir + "/" + kind + "/" + stamp + "/" + p
		if _, err := s.Stat(ctx, dest); err == nil {
			continue // ya hay uno con ese nombre: probamos con el siguiente sufijo
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err := s.Move(ctx, p, dest); err != nil {
			return "", err
		}
		return dest, nil
	}
	return "", fmt.Errorf("demasiadas copias de %q en el mismo segundo", p)
}

// List devuelve todo lo que hay en la papelera de s, de lo más reciente a lo más
// antiguo. Ignora lo que no tenga el formato esperado.
func List(ctx context.Context, s store.Store) ([]Item, error) {
	var items []Item
	for _, kind := range kinds {
		entries, err := s.ListDir(ctx, scan.ReservedDir+"/"+kind)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for rel, e := range entries {
			if e.IsDir {
				continue
			}
			if it, ok := parseItem(kind, rel, e); ok {
				items = append(items, it)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].Deleted.Equal(items[j].Deleted) {
			return items[i].Deleted.After(items[j].Deleted)
		}
		return items[i].ID < items[j].ID
	})
	return items, nil
}

func parseItem(kind, rel string, e store.Entry) (Item, bool) {
	i := strings.Index(rel, "/")
	if i <= 0 || i == len(rel)-1 {
		return Item{}, false
	}
	t, ok := parseStamp(rel[:i])
	if !ok {
		return Item{}, false
	}
	return Item{ID: kind + "/" + rel, Kind: kind, Path: rel[i+1:], Deleted: t, Size: e.Size}, true
}

// parseStamp lee "AAAAMMDD-HHMMSS" con un sufijo opcional "-N".
func parseStamp(s string) (time.Time, bool) {
	if len(s) < len(stampLayout) {
		return time.Time{}, false
	}
	t, err := time.Parse(stampLayout, s[:len(stampLayout)])
	if err != nil {
		return time.Time{}, false
	}
	if rest := s[len(stampLayout):]; rest != "" {
		if rest[0] != '-' || len(rest) == 1 {
			return time.Time{}, false
		}
		for _, c := range rest[1:] {
			if c < '0' || c > '9' {
				return time.Time{}, false
			}
		}
	}
	return t, true
}

// Restore copia un elemento de la papelera de "from" al almacén "to" y lo retira
// de la papelera. Si la ruta original ya existe en "to" (o si es una versión
// anterior), lo restaura con otro nombre para no pisar nada. Devuelve la ruta
// en la que ha quedado.
func Restore(ctx context.Context, from, to store.Store, it Item) (string, error) {
	rc, meta, err := from.Open(ctx, it.storePath())
	if err != nil {
		return "", err
	}

	target := it.Path
	if it.Kind == KindVersions || exists(ctx, to, target) {
		label := "restaurado " + it.Deleted.Format(stampLayout)
		if it.Kind == KindVersions {
			label = "versión " + it.Deleted.Format(stampLayout)
		}
		target, err = freeName(ctx, to, it.Path, label)
		if err != nil {
			rc.Close()
			return "", err
		}
	}

	_, putErr := to.Put(ctx, target, rc, meta)
	rc.Close() // en Windows no se puede borrar un archivo abierto
	if putErr != nil {
		return "", putErr
	}

	if err := from.Delete(ctx, it.storePath()); err == nil {
		pruneEmptyDirs(ctx, from)
	}
	return target, nil
}

// Purge borra de la papelera lo que incumpla la política: primero lo que supere
// MaxAge y después, empezando por lo más antiguo, lo necesario para no pasar de
// MaxBytes. Devuelve cuántas entradas se borraron.
func Purge(ctx context.Context, s store.Store, pol Policy, now time.Time) (int, error) {
	items, err := List(ctx, s)
	if err != nil {
		return 0, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Deleted.Before(items[j].Deleted) })

	var total int64
	for _, it := range items {
		total += it.Size
	}

	removed := 0
	for _, it := range items {
		expired := pol.MaxAge > 0 && now.Sub(it.Deleted) > pol.MaxAge
		tooBig := pol.MaxBytes > 0 && total > pol.MaxBytes
		if !expired && !tooBig {
			continue
		}
		if err := s.Delete(ctx, it.storePath()); err != nil {
			return removed, err
		}
		total -= it.Size
		removed++
	}
	if removed > 0 {
		pruneEmptyDirs(ctx, s)
	}
	return removed, nil
}

// Clear vacía la papelera y devuelve cuántas entradas había.
func Clear(ctx context.Context, s store.Store) (int, error) {
	items, err := List(ctx, s)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, it := range items {
		if err := s.Delete(ctx, it.storePath()); err != nil {
			return removed, err
		}
		removed++
	}
	if removed > 0 {
		pruneEmptyDirs(ctx, s)
	}
	return removed, nil
}

// pruneEmptyDirs borra las carpetas vacías que quedan tras vaciar entradas.
// Es un esfuerzo razonable: lo que no esté vacío simplemente no se borra.
func pruneEmptyDirs(ctx context.Context, s store.Store) {
	for _, kind := range kinds {
		base := scan.ReservedDir + "/" + kind
		entries, err := s.ListDir(ctx, base)
		if err != nil {
			continue
		}
		var dirs []string
		for rel, e := range entries {
			if e.IsDir {
				dirs = append(dirs, rel)
			}
		}
		// Las más profundas primero (una subcarpeta siempre tiene la ruta más larga).
		sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
		for _, d := range dirs {
			s.Delete(ctx, base+"/"+d)
		}
	}
}

// exists dice si algo existe en s; ante un error distinto de «no existe», por
// prudencia responde que sí.
func exists(ctx context.Context, s store.Store, p string) bool {
	_, err := s.Stat(ctx, p)
	if err == nil {
		return true
	}
	return !errors.Is(err, fs.ErrNotExist)
}

func freeName(ctx context.Context, s store.Store, p, label string) (string, error) {
	for n := 1; n < 1000; n++ {
		l := label
		if n > 1 {
			l = fmt.Sprintf("%s %d", label, n)
		}
		cand := suffixName(p, l)
		if !exists(ctx, s, cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("no encuentro un nombre libre para %q", p)
}

// suffixName inserta " (label)" antes de la extensión:
// "docs/a.txt" → "docs/a (label).txt".
func suffixName(p, label string) string {
	dir, file := path.Split(p)
	ext := path.Ext(file)
	name := strings.TrimSuffix(file, ext)
	if name == "" { // archivo oculto como ".env": no tiene extensión
		name, ext = file, ""
	}
	return dir + name + " (" + label + ")" + ext
}
