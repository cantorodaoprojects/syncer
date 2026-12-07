// Package watch vigila un directorio (y todos sus subdirectorios) y avisa
// cuando hay cambios, agrupando las ráfagas de eventos con un debounce.
package watch

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Run vigila root hasta que ctx se cancele.
//
// Primero activa la vigilancia y después llama a onChange una vez (la
// sincronización inicial), de modo que ningún cambio ocurrido durante ella
// se pierde. Después llama a onChange cada vez que hay cambios, esperando
// a que pasen "debounce" sin nuevos eventos para agruparlos.
//
// onChange no recibe qué cambió: se vuelve a comparar todo el árbol. Es más
// simple y más robusto que interpretar cada evento (renombrados, borrados,
// carpetas nuevas...), y lo optimizaremos más adelante si hace falta.
func Run(ctx context.Context, root string, debounce time.Duration, onChange func() error, logf func(format string, args ...any)) error {
	w, err := fsnotify.NewBufferedWatcher(1024)
	if err != nil {
		return err
	}
	defer w.Close()

	if err := addRecursive(w, root, logf); err != nil {
		return err
	}

	if err := onChange(); err != nil {
		logf("ERROR sincronizando: %v", err)
	}

	var timer *time.Timer
	var timerC <-chan time.Time
	trigger := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
			timerC = timer.C
		} else {
			timer.Reset(debounce)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil

		case ev, ok := <-w.Events:
			if !ok {
				return nil
			}
			// Un cambio de permisos o atributos no altera el contenido.
			if ev.Op == fsnotify.Chmod {
				continue
			}
			// fsnotify no es recursivo: si aparece un directorio nuevo,
			// hay que empezar a vigilarlo también.
			if ev.Has(fsnotify.Create) {
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					if err := addRecursive(w, ev.Name, logf); err != nil {
						logf("AVISO: no se puede vigilar %s: %v", ev.Name, err)
					}
				}
			}
			trigger()

		case err, ok := <-w.Errors:
			if !ok {
				return nil
			}
			logf("ERROR del vigilante: %v", err)

		case <-timerC:
			if err := onChange(); err != nil {
				logf("ERROR sincronizando: %v", err)
			}
		}
	}
}

// addRecursive añade a la vigilancia dir y todos sus subdirectorios.
func addRecursive(w *fsnotify.Watcher, dir string, logf func(format string, args ...any)) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil // algo desapareció mientras recorríamos: se ignora
		}
		if !d.IsDir() {
			return nil
		}
		if err := w.Add(path); err != nil {
			logf("AVISO: no se puede vigilar %s: %v", path, err)
		}
		return nil
	})
}
