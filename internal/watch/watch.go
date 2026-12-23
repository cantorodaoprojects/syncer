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

// retryDelays son las esperas antes de reintentar tras un fallo, cada vez más
// largas. Los fallos suelen ser pasajeros (un archivo abierto por otro programa,
// un disco que tarda en aparecer) y, sin reintento, un archivo que falló se
// quedaría sin sincronizar hasta el siguiente cambio. Es variable para los tests.
var retryDelays = []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}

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
	return run(ctx, root, debounce, onChange, logf, false)
}

// RunWithoutInitial es como Run pero sin la sincronización inicial: para cuando
// otro vigilante ya se ocupa de ella.
func RunWithoutInitial(ctx context.Context, root string, debounce time.Duration, onChange func() error, logf func(format string, args ...any)) error {
	return run(ctx, root, debounce, onChange, logf, true)
}

func run(ctx context.Context, root string, debounce time.Duration, onChange func() error, logf func(format string, args ...any), skipInitial bool) error {
	src, err := newSource(root, logf)
	if err != nil {
		return err
	}
	defer src.close()

	var timer *time.Timer
	var timerC <-chan time.Time
	arm := func(d time.Duration) {
		if timer == nil {
			timer = time.NewTimer(d)
			timerC = timer.C
		} else {
			timer.Reset(d)
		}
	}

	// runSync llama a onChange y, si falla, programa un reintento con espera
	// creciente. Un cambio nuevo adelanta el reintento (vuelve a la espera normal).
	failures := 0
	runSync := func() {
		err := onChange()
		if err == nil {
			failures = 0
			return
		}
		d := retryDelays[min(failures, len(retryDelays)-1)]
		failures++
		logf("ERROR sincronizando: %v (se reintentará en %s)", err, d)
		arm(d)
	}

	if !skipInitial {
		runSync() // la sincronización inicial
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
			arm(debounce)

		case err := <-src.errs:
			logf("ERROR del vigilante: %v", err)

		case <-timerC:
			runSync()
		}
	}
}
