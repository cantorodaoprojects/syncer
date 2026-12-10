// Package engine une configuración, comparación, copia y vigilancia:
// es lo que ejecuta cada par origen -> destino.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"syncer/internal/config"
	"syncer/internal/ignore"
	"syncer/internal/mirror"
	"syncer/internal/scan"
	"syncer/internal/watch"
)

// Logf es la función con la que el motor informa de lo que hace.
type Logf = func(format string, args ...any)

// Job es un par origen -> destino listo para ejecutarse.
type Job struct {
	Name   string
	Src    string
	Dst    string
	Delete bool
	ignore *ignore.Matcher
}

// NewJob prepara un par combinando los patrones globales con los del par.
func NewJob(p config.Pair, globalIgnore []string) (Job, error) {
	if err := mirror.ValidateRoots(p.Source, p.Destination); err != nil {
		return Job{}, err
	}
	patterns := append(append([]string(nil), globalIgnore...), p.Ignore...)
	m, err := ignore.New(patterns)
	if err != nil {
		return Job{}, err
	}
	return Job{Name: p.Name, Src: p.Source, Dst: p.Destination, Delete: p.Delete, ignore: m}, nil
}

// JobsFromConfig crea los trabajos de todos los pares que no estén pausados.
func JobsFromConfig(cfg config.Config) ([]Job, error) {
	var jobs []Job
	for _, p := range cfg.Pairs {
		if p.Paused {
			continue
		}
		j, err := NewJob(p, cfg.Ignore)
		if err != nil {
			return nil, fmt.Errorf("par %q: %w", p.Name, err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// SyncOnce compara origen y destino y aplica (o simula, con dryRun) los
// cambios. Devuelve el número de acciones planificadas.
//
// Si el origen no se puede leer (p. ej. un disco desconectado) devuelve un
// error sin tocar nada: un origen ilegible nunca significa "borrar el destino".
func (j Job) SyncOnce(dryRun bool, logf Logf) (int, error) {
	if !dryRun {
		if err := os.MkdirAll(j.Dst, 0o755); err != nil {
			return 0, err
		}
	}

	srcScan, err := scan.DirWithIgnore(j.Src, j.ignore.Match)
	if err != nil {
		return 0, fmt.Errorf("escaneando origen: %w", err)
	}
	dstScan, err := scan.DirWithIgnore(j.Dst, j.ignore.Match)
	if err != nil {
		if dryRun && errors.Is(err, fs.ErrNotExist) {
			dstScan = map[string]scan.Entry{} // en simulación, un destino inexistente cuenta como vacío
		} else {
			return 0, fmt.Errorf("escaneando destino: %w", err)
		}
	}

	actions, conflicts := mirror.Plan(srcScan, dstScan, j.Delete)
	for _, c := range conflicts {
		logf("CONFLICTO (archivo en un lado, directorio en el otro; no se toca): %s", c)
	}
	if len(actions) == 0 {
		return 0, nil
	}

	if dryRun {
		for _, a := range actions {
			logf("%s %s", a.Kind, a.Path)
		}
		logf("%d acciones (simulación, no se ha tocado nada)", len(actions))
		return len(actions), nil
	}

	res := mirror.Apply(j.Src, j.Dst, actions, logf)
	logf("Hecho: %d directorios creados, %d archivos copiados, %d elementos borrados, %d errores",
		res.Created, res.Copied, res.Deleted, len(res.Errors))
	if len(res.Errors) > 0 {
		return len(actions), fmt.Errorf("%d acciones han fallado", len(res.Errors))
	}
	return len(actions), nil
}

// Watch sincroniza una vez y después vigila el origen hasta que ctx se cancele.
func (j Job) Watch(ctx context.Context, debounce time.Duration, logf Logf) error {
	onChange := func() error {
		_, err := j.SyncOnce(false, logf)
		return err
	}
	return watch.Run(ctx, j.Src, debounce, onChange, logf)
}

// Prefixed devuelve un logf que antepone el nombre del par a cada línea.
func (j Job) Prefixed(logf Logf) Logf {
	return func(format string, args ...any) {
		logf("[%s] %s", j.Name, fmt.Sprintf(format, args...))
	}
}

// RunAll vigila todos los trabajos a la vez hasta que ctx se cancele. Si un
// par falla al arrancar (por ejemplo, su origen no existe) se informa y los
// demás continúan; solo devuelve error si ninguno pudo arrancar.
func RunAll(ctx context.Context, jobs []Job, debounce time.Duration, logf Logf) error {
	if len(jobs) == 0 {
		return errors.New("no hay pares activos que sincronizar")
	}

	var wg sync.WaitGroup
	var failed atomic.Int32
	for _, j := range jobs {
		wg.Add(1)
		go func(j Job) {
			defer wg.Done()
			jlog := j.Prefixed(logf)
			if err := j.Watch(ctx, debounce, jlog); err != nil {
				jlog("ERROR: %v", err)
				failed.Add(1)
			}
		}(j)
	}
	wg.Wait()

	if int(failed.Load()) == len(jobs) {
		return errors.New("ningún par ha podido arrancar")
	}
	return nil
}
