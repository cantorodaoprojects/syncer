// Package watch vigila un directorio (y todos sus subdirectorios) y avisa
// cuando hay cambios, agrupando las ráfagas de eventos con un debounce.
//
// La detección de cambios depende del sistema operativo:
//   - Windows (source_windows.go): un único ReadDirectoryChangesW recursivo
//     sobre la raíz. Así no queda ningún manejador abierto en las subcarpetas
//     y Windows permite moverlas o borrarlas (p. ej. desde el Explorador).
//   - Resto (source_fsnotify.go): fsnotify, con un watch por directorio.
package watch

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// source avisa de que algo ha cambiado bajo la raíz vigilada. No dice qué:
// quien lo usa vuelve a comparar todo el árbol.
type source struct {
	changes <-chan struct{} // una señal por ráfaga de cambios; se cierra si la vigilancia termina sola
	errs    <-chan error    // avisos y errores del vigilante
	close   func()          // detiene la vigilancia y libera recursos
}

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
	src, err := newSource(root, logf)
	if err != nil {
		return err
	}
	defer src.close()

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

		case _, ok := <-src.changes:
			if !ok {
				select {
				case err := <-src.errs:
					return fmt.Errorf("la vigilancia se detuvo: %w", err)
				default:
					return errors.New("la vigilancia se detuvo")
				}
			}
			trigger()

		case err := <-src.errs:
			logf("ERROR del vigilante: %v", err)

		case <-timerC:
			if err := onChange(); err != nil {
				logf("ERROR sincronizando: %v", err)
			}
		}
	}
}
