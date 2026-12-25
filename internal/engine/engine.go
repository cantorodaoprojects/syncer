// Package engine une configuración, comparación, copia y vigilancia:
// es lo que ejecuta cada par origen -> destino.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"sync/atomic"
	"time"

	"syncer/internal/config"
	"syncer/internal/ignore"
	"syncer/internal/mirror"
	"syncer/internal/planner"
	"syncer/internal/scan"
	"syncer/internal/state"
	"syncer/internal/store"
	"syncer/internal/trash"
	"syncer/internal/watch"
)

// Logf es la función con la que el motor informa de lo que hace.
type Logf = func(format string, args ...any)

// Job es un par origen -> destino listo para ejecutarse.
type Job struct {
	ID     string // identificador estable del par (vacío si no tiene)
	Name   string
	Src    string // carpeta de origen (la que se vigila)
	Dst    string
	Delete bool

	ignore   *ignore.Matcher
	srcStore store.Store
	dstStore store.Store

	trashOn     bool
	trashPolicy trash.Policy
	trashState  *purgeState

	mode     planner.Mode
	conflict planner.ConflictPolicy
	db       *state.DB // base de la sincronización (obligatoria en modo bidireccional)
}

// WithState devuelve una copia del trabajo que guarda y lee su base en db.
func (j Job) WithState(db *state.DB) Job {
	j.db = db
	return j
}

// purgeState recuerda cuándo se limpió la papelera por última vez. Es un
// puntero para que lo compartan todas las copias del Job.
type purgeState struct {
	mu   sync.Mutex
	last time.Time
}

// WithTrash devuelve una copia del trabajo que guarda en la papelera del destino
// lo que borre o sobrescriba, y la limpia según la política indicada.
func (j Job) WithTrash(p trash.Policy) Job {
	j.trashOn = true
	j.trashPolicy = p
	j.trashState = &purgeState{}
	return j
}

// SrcStore y DstStore dan acceso a los almacenes del par (por ejemplo, para la papelera).
func (j Job) SrcStore() store.Store { return j.srcStore }
func (j Job) DstStore() store.Store { return j.dstStore }

// TwoWay dice si el par es bidireccional.
func (j Job) TwoWay() bool { return j.mode == planner.TwoWay }

// TrashPolicy convierte la configuración de la papelera en una política de limpieza.
func TrashPolicy(c config.TrashConfig) trash.Policy {
	return trash.Policy{
		MaxAge:   time.Duration(c.RetentionDays) * 24 * time.Hour,
		MaxBytes: int64(c.MaxSizeMB) << 20,
	}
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
	mode := modeOf(p)
	return Job{
		ID:       p.ID,
		Name:     p.Name,
		Src:      p.Source,
		Dst:      p.Destination,
		Delete:   mode == planner.Mirror,
		mode:     mode,
		conflict: conflictPolicy(p.Conflict),
		ignore:   m,
		srcStore: store.NewLocal(p.Source),
		dstStore: store.NewLocal(p.Destination),
	}, nil
}

// JobsFromConfig crea los trabajos de todos los pares que no estén pausados.
func JobsFromConfig(cfg config.Config) ([]Job, error) {
	var jobs []Job
	ts := cfg.TrashSettings()
	for _, p := range cfg.Pairs {
		if p.Paused {
			continue
		}
		j, err := NewJob(p, cfg.Ignore)
		if err != nil {
			return nil, fmt.Errorf("par %q: %w", p.Name, err)
		}
		if ts.Enabled {
			j = j.WithTrash(TrashPolicy(ts))
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// SyncOnce compara origen y destino y aplica (o simula, con dryRun) los
// cambios. Devuelve el número de acciones planificadas. Si ctx se cancela, se
// interrumpe y devuelve el error del contexto.
//
// Si el origen no se puede leer (p. ej. un disco desconectado) devuelve un
// error sin tocar nada: un origen ilegible nunca significa "borrar el destino".
func (j Job) SyncOnce(ctx context.Context, dryRun bool, logf Logf) (int, error) {
	if j.mode == planner.TwoWay {
		return j.syncTwoWay(ctx, dryRun, logf)
	}
	if !dryRun {
		if err := j.dstStore.EnsureRoot(ctx); err != nil {
			return 0, err
		}
		defer j.maybePurge(ctx, logf)
	}

	srcScan, err := j.srcStore.List(ctx, j.ignore.Match)
	if err != nil {
		return 0, fmt.Errorf("escaneando origen: %w", err)
	}
	dstScan, err := j.dstStore.List(ctx, j.ignore.Match)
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

	res := mirror.Apply(ctx, j.srcStore, j.dstStore, actions, mirror.Options{Trash: j.trashOn}, logf)
	if err := ctx.Err(); err != nil {
		logf("Sincronización interrumpida")
		return len(actions), err
	}
	logf("Hecho: %d directorios creados, %d archivos copiados, %d elementos borrados, %d errores",
		res.Created, res.Copied, res.Deleted, len(res.Errors))
	if len(res.Errors) > 0 {
		return len(actions), fmt.Errorf("%d acciones han fallado", len(res.Errors))
	}
	return len(actions), nil
}

// maybePurge limpia la papelera del destino si hace más de una hora de la
// última vez (la primera sincronización siempre la limpia).
func (j Job) maybePurge(ctx context.Context, logf Logf) {
	if !j.trashOn || j.trashState == nil || ctx.Err() != nil {
		return
	}
	st := j.trashState
	st.mu.Lock()
	due := time.Since(st.last) > time.Hour
	if due {
		st.last = time.Now()
	}
	st.mu.Unlock()
	if !due {
		return
	}

	stores := []store.Store{j.dstStore}
	if j.mode == planner.TwoWay {
		stores = append(stores, j.srcStore) // en bidireccional las dos carpetas tienen papelera
	}
	for _, s := range stores {
		n, err := trash.Purge(ctx, s, j.trashPolicy, time.Now())
		switch {
		case err != nil && ctx.Err() == nil:
			logf("AVISO: no se pudo limpiar la papelera: %v", err)
		case n > 0:
			logf("Papelera: %d entradas antiguas eliminadas", n)
		}
	}
}

// Watch sincroniza una vez y después vigila el origen hasta que ctx se cancele.
func (j Job) Watch(ctx context.Context, debounce time.Duration, logf Logf) error {
	onChange := func() error {
		_, err := j.SyncOnce(ctx, false, logf)
		if err != nil && ctx.Err() != nil {
			return nil // interrumpido al parar: no es un fallo
		}
		return err
	}
	return j.WatchAll(ctx, debounce, onChange, logf)
}

// WatchAll vigila lo que haga falta para este par y llama a onChange cuando hay
// cambios: la carpeta de origen y, en modo bidireccional, también la de destino
// (con las pasadas de los dos vigilantes serializadas).
func (j Job) WatchAll(ctx context.Context, debounce time.Duration, onChange func() error, logf Logf) error {
	if j.mode != planner.TwoWay {
		return watch.Run(ctx, j.Src, debounce, onChange, logf)
	}

	var mu sync.Mutex
	serial := func() error {
		mu.Lock()
		defer mu.Unlock()
		return onChange()
	}

	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()
	roots := []string{j.Src, j.Dst}
	errc := make(chan error, len(roots))
	for i, r := range roots {
		first := i == 0
		go func(root string) {
			if first {
				errc <- watch.Run(ctx2, root, debounce, serial, logf)
			} else { // la pasada inicial ya la hace el primero
				errc <- watch.RunWithoutInitial(ctx2, root, debounce, serial, logf)
			}
		}(r)
	}
	err := <-errc // el primero que termine: por error o porque se canceló
	cancel()
	for i := 1; i < len(roots); i++ {
		<-errc
	}
	return err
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
