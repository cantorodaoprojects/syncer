//go:build !windows

package watch

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// newSource vigila root con fsnotify, que no es recursivo: hay un watch por
// directorio y se añaden los directorios nuevos según aparecen.
func newSource(root string, logf func(format string, args ...any)) (*source, error) {
	w, err := fsnotify.NewBufferedWatcher(1024)
	if err != nil {
		return nil, err
	}
	if err := addRecursive(w, root, logf); err != nil {
		w.Close()
		return nil, err
	}

	changes := make(chan struct{}, 1)
	errs := make(chan error, 4)
	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)
		defer close(changes)
		for {
			select {
			case <-stop:
				return

			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				// Un cambio de permisos o atributos no altera el contenido.
				if ev.Op == fsnotify.Chmod {
					continue
				}
				// Si aparece un directorio nuevo, hay que vigilarlo también.
				if ev.Has(fsnotify.Create) {
					if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
						if err := addRecursive(w, ev.Name, logf); err != nil {
							logf("AVISO: no se puede vigilar %s: %v", ev.Name, err)
						}
					}
				}
				select {
				case changes <- struct{}{}:
				default: // ya hay una señal pendiente: se agrupan
				}

			case err, ok := <-w.Errors:
				if !ok {
					return
				}
				select {
				case errs <- err:
				default:
				}
			}
		}
	}()

	var once sync.Once
	return &source{
		changes: changes,
		errs:    errs,
		close: func() {
			once.Do(func() {
				close(stop)
				<-done
				w.Close()
			})
		},
	}, nil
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
