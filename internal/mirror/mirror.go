// Package mirror calcula y aplica las acciones necesarias para que un
// directorio destino refleje un directorio origen (sincronización unidireccional).
package mirror

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"syncer/internal/scan"
	"syncer/internal/store"
)

// Kind es el tipo de acción a realizar en el destino.
type Kind int

const (
	MakeDir Kind = iota
	CopyFile
	Delete
)

func (k Kind) String() string {
	switch k {
	case MakeDir:
		return "MKDIR"
	case CopyFile:
		return "COPY"
	case Delete:
		return "DELETE"
	}
	return "?"
}

// Action es una operación sobre una ruta relativa (separador "/").
type Action struct {
	Kind Kind
	Path string
}

// Algunos sistemas de ficheros (p. ej. FAT) guardan las fechas con precisión
// de 2 segundos, así que toleramos esa diferencia al comparar.
const mtimeTolerance = 2 * time.Second

func sameFile(a, b scan.Entry) bool {
	if a.Size != b.Size {
		return false
	}
	diff := a.ModTime.Sub(b.ModTime)
	if diff < 0 {
		diff = -diff
	}
	return diff <= mtimeTolerance
}

func under(conflicts []string, p string) bool {
	for _, c := range conflicts {
		if strings.HasPrefix(p, c+"/") {
			return true
		}
	}
	return false
}

// Plan compara los inventarios de origen y destino y devuelve las acciones
// necesarias. No toca el disco. Si deleteExtra es true, también planifica
// borrar del destino lo que no exista en el origen.
//
// Los conflictos son rutas que son archivo en un lado y directorio en el
// otro: se informan y no se tocan.
func Plan(src, dst map[string]scan.Entry, deleteExtra bool) (actions []Action, conflicts []string) {
	paths := make([]string, 0, len(src))
	for p := range src {
		paths = append(paths, p)
	}
	sort.Strings(paths) // un directorio siempre va antes que su contenido

	for _, p := range paths {
		if under(conflicts, p) {
			continue
		}
		s := src[p]
		d, exists := dst[p]
		switch {
		case !exists:
			if s.IsDir {
				actions = append(actions, Action{MakeDir, p})
			} else {
				actions = append(actions, Action{CopyFile, p})
			}
		case s.IsDir != d.IsDir:
			conflicts = append(conflicts, p)
		case !s.IsDir && !sameFile(s, d):
			actions = append(actions, Action{CopyFile, p})
		}
	}

	if deleteExtra {
		var extras []string
		for p := range dst {
			if _, ok := src[p]; !ok {
				extras = append(extras, p)
			}
		}
		// Orden inverso: el contenido se borra antes que su directorio.
		sort.Sort(sort.Reverse(sort.StringSlice(extras)))
		for _, p := range extras {
			actions = append(actions, Action{Delete, p})
		}
	}
	return actions, conflicts
}

// ValidateRoots rechaza combinaciones peligrosas: mismo directorio, o uno
// dentro del otro (provocaría copias recursivas).
func ValidateRoots(src, dst string) error {
	a, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	b, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if within(a, b) || within(b, a) {
		return fmt.Errorf("origen y destino no pueden ser el mismo directorio ni estar uno dentro del otro")
	}
	return nil
}

// within indica si child es parent o está dentro de parent.
func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// Result resume lo ocurrido al aplicar las acciones.
type Result struct {
	Created int
	Copied  int
	Deleted int
	Errors  []error
}

// Apply ejecuta las acciones sobre dst, leyendo de src. Si una falla, registra
// el error y continúa con las demás. Si ctx se cancela, se detiene.
func Apply(ctx context.Context, src, dst store.Store, actions []Action, logf func(format string, args ...any)) Result {
	var res Result
	for _, a := range actions {
		if err := ctx.Err(); err != nil {
			res.Errors = append(res.Errors, err)
			break
		}

		var err error
		switch a.Kind {
		case MakeDir:
			err = dst.Mkdir(ctx, a.Path)
			if err == nil {
				res.Created++
			}
		case CopyFile:
			err = copyFile(ctx, src, dst, a.Path)
			if err == nil {
				res.Copied++
			}
		case Delete:
			err = dst.Delete(ctx, a.Path)
			if err == nil {
				res.Deleted++
			}
		}

		if err != nil {
			res.Errors = append(res.Errors, fmt.Errorf("%s %s: %w", a.Kind, a.Path, err))
			logf("ERROR %s %s: %v", a.Kind, a.Path, err)
			continue
		}
		logf("%s %s", a.Kind, a.Path)
	}
	return res
}

// copyFile lee un archivo de src y lo escribe en dst. Los metadatos (tamaño,
// fecha) son los del archivo realmente abierto, no los del último listado.
func copyFile(ctx context.Context, src, dst store.Store, p string) error {
	rc, meta, err := src.Open(ctx, p)
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = dst.Put(ctx, p, rc, meta)
	return err
}
