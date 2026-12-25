// Package manager controla el motor de sincronización mientras la aplicación
// está en marcha: arranca y para los vigilantes, permite pausar y reanudar,
// aplica cambios de configuración en caliente y lleva el estado de cada par.
package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"

	"syncer/internal/config"
	"syncer/internal/engine"
	"syncer/internal/state"
	"syncer/internal/store"
	"syncer/internal/trash"
)

// Estados posibles de un par y del conjunto.
const (
	StateIdle    = "idle"    // al día
	StateSyncing = "syncing" // copiando
	StatePaused  = "paused"  // pausado
	StateError   = "error"   // último intento fallido
)

// retryDelay es la espera antes de reintentar un par cuya vigilancia falló
// (por ejemplo, un origen en un disco desconectado). Es variable para los tests.
var retryDelay = 15 * time.Second

// maxRetryDelay es el tope de la espera creciente entre reintentos.
var maxRetryDelay = 5 * time.Minute

// PairStatus es el estado de un par.
type PairStatus struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	LastSync    int64  `json:"last_sync"` // segundos Unix de la última comprobación correcta; 0 si nunca
	LastError   string `json:"last_error"`
	LastActions int    `json:"last_actions"` // acciones realizadas en la última sincronización
	Conflicts   int    `json:"conflicts"`   // conflictos pendientes de resolver
}

// Status es el estado de toda la aplicación.
type Status struct {
	Paused bool         `json:"paused"`
	State  string       `json:"state"` // resumen: paused > syncing > error > idle
	Pairs  []PairStatus `json:"pairs"`
}

// Manager gobierna el motor. Es seguro usarlo desde varias goroutines.
type Manager struct {
	path string
	logf engine.Logf

	statePath string                 // base de datos de estado; vacío = no se guarda nada
	db        *state.DB              // nil si no hay base de datos (o no se pudo abrir)
	saved     map[string]state.Run   // resultados guardados de la última ejecución, por ID de par
	warnOnce  sync.Once              // para avisar una sola vez si falla el guardado
	locksMu   sync.Mutex             // protege locks
	locks     map[string]*sync.Mutex // un candado por par: una pasada y una resolución a mano no se pisan

	opMu sync.Mutex // serializa las operaciones: Start, Pause, Resume, Apply, Stop

	mu     sync.Mutex // protege el estado de abajo
	cfg    config.Config
	paused bool
	status map[string]*PairStatus
	cancel context.CancelFunc
	done   chan struct{}
}

func key(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// New carga la configuración (cfgPath vacío = la ruta por defecto). Si el
// fichero no existe, crea uno inicial sin pares. No arranca nada todavía.
func New(cfgPath string, logf engine.Logf, opts ...Option) (*Manager, error) {
	path := cfgPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return nil, err
		}
		path = p
	}

	cfg, err := config.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = config.Default()
		if err := config.Save(path, cfg); err != nil {
			return nil, fmt.Errorf("creando %s: %w", path, err)
		}
		logf("Creada la configuración inicial: %s", path)
	} else if err != nil {
		return nil, fmt.Errorf("configuración %s:\n%w", path, err)
	} else if cfg.EnsureIDs() {
		// Configuraciones de versiones anteriores: se asigna un identificador a cada par y se guarda.
		if err := config.Save(path, cfg); err != nil {
			return nil, fmt.Errorf("actualizando %s: %w", path, err)
		}
		logf("Configuración actualizada: se asignó un identificador a cada par")
	}

	m := &Manager{path: path, logf: logf, cfg: cfg, status: map[string]*PairStatus{}}
	for _, o := range opts {
		o(m)
	}
	m.openState()
	return m, nil
}

// Option ajusta un Manager al crearlo.
type Option func(*Manager)

// WithStatePath guarda el estado (resultado de la última pasada de cada par y la
// base para la sincronización bidireccional) en una base de datos SQLite en esa
// ruta. Sin esta opción no se guarda nada entre ejecuciones.
func WithStatePath(path string) Option {
	return func(m *Manager) { m.statePath = path }
}

// openState abre la base de datos de estado. Si falla, el programa sigue
// funcionando sin guardar el estado: nunca debe impedir sincronizar.
func (m *Manager) openState() {
	if m.statePath == "" {
		return
	}
	db, aside, err := state.OpenOrRecover(m.statePath)
	if err != nil {
		m.logf("AVISO: no se pudo abrir la base de datos de estado (%s): %v. Se continúa sin guardar el estado.", m.statePath, err)
		return
	}
	if aside != "" {
		m.logf("AVISO: la base de datos de estado estaba dañada; se apartó en %s y se creó una nueva", aside)
	}
	m.db = db

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runs, err := db.ListRuns(ctx)
	if err != nil {
		m.logf("AVISO: no se pudo leer el estado guardado: %v", err)
	}
	m.saved = runs
	m.pruneState()
}

// pruneState borra el estado guardado de los pares que ya no existen.
func (m *Manager) pruneState() {
	if m.db == nil {
		return
	}
	cfg := m.Config()
	keep := make([]string, 0, len(cfg.Pairs))
	for _, p := range cfg.Pairs {
		if p.ID != "" {
			keep = append(keep, p.ID)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.db.PrunePairs(ctx, keep); err != nil {
		m.logf("AVISO: no se pudo limpiar el estado guardado: %v", err)
	}
}

// saveRun guarda el resultado de la última pasada de un par.
func (m *Manager) saveRun(id string, st PairStatus) {
	if m.db == nil || id == "" {
		return
	}
	run := state.Run{LastActions: st.LastActions, LastError: st.LastError}
	if st.LastSync > 0 {
		run.LastSync = time.Unix(st.LastSync, 0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.db.PutRun(ctx, id, run); err != nil {
		m.warnOnce.Do(func() { m.logf("AVISO: no se pudo guardar el estado: %v", err) })
	}
}

// Close detiene el motor y cierra la base de datos de estado.
func (m *Manager) Close() {
	m.Stop()
	if m.db != nil {
		m.db.Close()
		m.db = nil
	}
}

// Path devuelve la ruta del fichero de configuración en uso.
func (m *Manager) Path() string { return m.path }

// Config devuelve la configuración actual.
func (m *Manager) Config() config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Start arranca la sincronización (salvo que esté en pausa).
func (m *Manager) Start() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	return m.startEngine()
}

// Stop detiene la sincronización y espera a que termine.
func (m *Manager) Stop() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopEngine()
}

// Pause detiene la sincronización de todos los pares. Los cambios que ocurran
// durante la pausa se sincronizan al reanudar.
func (m *Manager) Pause() {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	m.paused = true
	m.mu.Unlock()

	m.stopEngine()

	m.mu.Lock()
	m.resetStatusLocked()
	m.mu.Unlock()
	m.logf("Sincronización en pausa")
}

// Resume reanuda la sincronización: empieza con una pasada completa.
func (m *Manager) Resume() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	m.paused = false
	m.mu.Unlock()

	m.logf("Sincronización reanudada")
	return m.startEngine()
}

// Apply valida y guarda una configuración nueva y reinicia el motor con ella.
// Si la configuración no es válida, no cambia nada.
func (m *Manager) Apply(cfg config.Config) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if err := config.Save(m.path, cfg); err != nil {
		return err
	}
	saved, err := config.Load(m.path) // lo que realmente quedó guardado, con valores por defecto
	if err != nil {
		return err
	}

	m.stopEngine()
	m.mu.Lock()
	m.cfg = saved
	m.mu.Unlock()
	m.pruneState()
	m.logf("Configuración aplicada (%d pares)", len(saved.Pairs))
	return m.startEngine()
}

// Status devuelve el estado actual.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := Status{Paused: m.paused, Pairs: make([]PairStatus, 0, len(m.cfg.Pairs))}
	syncing, failed, paused := false, false, 0
	for _, p := range m.cfg.Pairs {
		st, ok := m.status[key(p.Name)]
		if !ok {
			st = &PairStatus{Name: p.Name, State: StateIdle}
		}
		out.Pairs = append(out.Pairs, *st)
		switch st.State {
		case StateSyncing:
			syncing = true
		case StateError:
			failed = true
		case StatePaused:
			paused++
		}
	}

	switch {
	case m.paused, len(m.cfg.Pairs) > 0 && paused == len(m.cfg.Pairs):
		out.State = StatePaused
	case syncing:
		out.State = StateSyncing
	case failed:
		out.State = StateError
	default:
		out.State = StateIdle
	}
	return out
}

// startEngine arranca un vigilante por cada par activo. Hay que llamarlo con
// opMu tomado.
func (m *Manager) startEngine() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.resetStatusLocked()
	if m.paused {
		return nil
	}

	jobs, err := engine.JobsFromConfig(m.cfg)
	if err != nil {
		return err
	}
	if m.db != nil {
		for i := range jobs {
			jobs[i] = jobs[i].WithState(m.db)
		}
	}
	debounce := time.Duration(m.cfg.DebounceMs) * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func(j engine.Job) {
			defer wg.Done()
			m.runJob(ctx, j, debounce)
		}(j)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	m.cancel, m.done = cancel, done
	return nil
}

// stopEngine cancela los vigilantes y espera a que terminen. Hay que llamarlo
// con opMu tomado y sin mu (los vigilantes usan mu al terminar).
func (m *Manager) stopEngine() {
	m.mu.Lock()
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
		<-done
	}
}

func (m *Manager) resetStatusLocked() {
	old := m.status
	m.status = make(map[string]*PairStatus, len(m.cfg.Pairs))
	for _, p := range m.cfg.Pairs {
		st := &PairStatus{Name: p.Name, State: StateIdle}
		if prev, ok := old[key(p.Name)]; ok {
			// Se conserva lo ya sabido (pausar o cambiar otra carpeta no lo borra).
			st.LastSync, st.LastActions, st.LastError, st.Conflicts = prev.LastSync, prev.LastActions, prev.LastError, prev.Conflicts
		} else if run, ok := m.saved[p.ID]; ok && p.ID != "" {
			// De la ejecución anterior: la última vez que se comprobó. El error no se
			// recupera: puede estar resuelto y se volverá a ver en cuanto se sincronice.
			if !run.LastSync.IsZero() {
				st.LastSync = run.LastSync.Unix()
			}
			st.LastActions = run.LastActions
		}
		if p.Paused || m.paused {
			st.State = StatePaused
		}
		m.status[key(p.Name)] = st
	}
}

func (m *Manager) update(name string, fn func(*PairStatus)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.status[key(name)]; ok {
		fn(st)
	}
}

// runJob vigila un par hasta que ctx se cancele, reintentando si la
// vigilancia falla.
func (m *Manager) runJob(ctx context.Context, j engine.Job, debounce time.Duration) {
	jlog := j.Prefixed(m.logf)

	onChange := func() error {
		m.update(j.Name, func(s *PairStatus) { s.State = StateSyncing })
		unlock := m.lockPair(j.ID)
		n, err := j.SyncOnce(ctx, false, jlog)
		unlock()
		conflicts := m.countConflicts(j.ID)
		if err != nil && ctx.Err() != nil {
			return nil // detenido a mitad (pausa o cambio de configuración): no es un fallo
		}
		var snapshot PairStatus
		m.update(j.Name, func(s *PairStatus) {
			s.LastActions = n
			s.Conflicts = conflicts
			if err != nil {
				s.State = StateError
				s.LastError = err.Error()
			} else {
				s.State = StateIdle
				s.LastError = ""
				s.LastSync = time.Now().Unix()
			}
			snapshot = *s
		})
		m.saveRun(j.ID, snapshot)
		return err
	}

	delay := retryDelay
	for {
		started := time.Now()
		err := j.WatchAll(ctx, debounce, onChange, jlog)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			delay = retryDelay // estuvo funcionando un buen rato: se empieza de nuevo
		}
		if err == nil {
			err = errors.New("la vigilancia terminó inesperadamente")
		}
		jlog("ERROR: %v (reintento en %s)", err, delay)
		m.update(j.Name, func(s *PairStatus) {
			s.State = StateError
			s.LastError = err.Error()
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, maxRetryDelay)
	}
}

// ---------------------------------------------------------------- papelera

func (m *Manager) jobFor(pair string) (engine.Job, error) {
	cfg := m.Config()
	for _, p := range cfg.Pairs {
		if key(p.Name) == key(pair) {
			j, err := engine.NewJob(p, cfg.Ignore)
			if err != nil {
				return engine.Job{}, err
			}
			if ts := cfg.TrashSettings(); ts.Enabled {
				j = j.WithTrash(engine.TrashPolicy(ts))
			}
			if m.db != nil {
				j = j.WithState(m.db)
			}
			return j, nil
		}
	}
	return engine.Job{}, fmt.Errorf("no existe la carpeta %q", pair)
}

// trashStores devuelve la papelera que se pide (side «src» o «dst»; vacío = «dst») y el
// almacén al que se restaura. En bidireccional se restaura en la misma carpeta de la que
// salió (la siguiente pasada lo sincroniza con la otra); en copiar y espejo el destino es la
// copia, y lo que se quiere recuperar es el archivo de trabajo, así que se restaura en el origen.
func trashStores(j engine.Job, side string) (from, to store.Store, err error) {
	switch side {
	case "src":
		return j.SrcStore(), j.SrcStore(), nil
	case "", "dst":
		if j.TwoWay() {
			return j.DstStore(), j.DstStore(), nil
		}
		return j.DstStore(), j.SrcStore(), nil
	}
	return nil, nil, fmt.Errorf("carpeta de papelera no válida: %q", side)
}

// TrashList lista lo que hay en la papelera de una de las carpetas de un par.
func (m *Manager) TrashList(ctx context.Context, pair, side string) ([]trash.Item, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return nil, err
	}
	from, _, err := trashStores(j, side)
	if err != nil {
		return nil, err
	}
	return trash.List(ctx, from)
}

// TrashRestore devuelve un elemento de la papelera a su carpeta (ver trashStores).
// Devuelve la ruta en la que quedó.
func (m *Manager) TrashRestore(ctx context.Context, pair, side, id string) (string, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return "", err
	}
	from, to, err := trashStores(j, side)
	if err != nil {
		return "", err
	}
	items, err := trash.List(ctx, from)
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if it.ID != id {
			continue
		}
		restored, err := trash.Restore(ctx, from, to, it)
		if err != nil {
			return "", err
		}
		m.logf("[%s] Restaurado %s como %s", j.Name, it.Path, restored)
		return restored, nil
	}
	return "", fmt.Errorf("ese elemento ya no está en la papelera")
}

// TrashEmpty vacía la papelera de una de las carpetas y devuelve cuántas entradas había.
func (m *Manager) TrashEmpty(ctx context.Context, pair, side string) (int, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return 0, err
	}
	from, _, err := trashStores(j, side)
	if err != nil {
		return 0, err
	}
	n, err := trash.Clear(ctx, from)
	if err == nil {
		m.logf("[%s] Papelera vaciada (%d entradas)", j.Name, n)
	}
	return n, err
}

// ---------------------------------------------------------------- conflictos

// lockPair bloquea las pasadas y resoluciones del par y devuelve la función que lo libera.
func (m *Manager) lockPair(id string) func() {
	if id == "" {
		return func() {}
	}
	m.locksMu.Lock()
	if m.locks == nil {
		m.locks = map[string]*sync.Mutex{}
	}
	l, ok := m.locks[id]
	if !ok {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	m.locksMu.Unlock()
	l.Lock()
	return l.Unlock
}

func (m *Manager) countConflicts(id string) int {
	if m.db == nil || id == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := m.db.ListConflicts(ctx, id)
	if err != nil {
		return 0
	}
	return len(list)
}

// ConflictInfo es un conflicto pendiente, tal como lo ve la interfaz.
type ConflictInfo struct {
	Path       string `json:"path"`
	Reason     string `json:"reason"`
	AInfo      string `json:"a_info"`
	BInfo      string `json:"b_info"`
	Detected   int64  `json:"detected"`   // segundos Unix
	Resolvable bool   `json:"resolvable"` // se puede resolver desde la interfaz
}

// Conflicts lista los conflictos pendientes de un par.
func (m *Manager) Conflicts(ctx context.Context, pair string) ([]ConflictInfo, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return nil, err
	}
	if m.db == nil {
		return nil, nil
	}
	list, err := m.db.ListConflicts(ctx, j.ID)
	if err != nil {
		return nil, err
	}
	out := make([]ConflictInfo, 0, len(list))
	for _, c := range list {
		out = append(out, ConflictInfo{
			Path: c.Path, Reason: c.Reason, AInfo: c.AInfo, BInfo: c.BInfo,
			Detected: c.DetectedAt.Unix(), Resolvable: c.Kind == state.ConflictContent,
		})
	}
	return out, nil
}

// ResolveConflict resuelve un conflicto a mano: choice es "a", "b" o "both".
func (m *Manager) ResolveConflict(ctx context.Context, pair, path, choice string) error {
	j, err := m.jobFor(pair)
	if err != nil {
		return err
	}
	unlock := m.lockPair(j.ID)
	defer unlock()
	if err := j.ResolveConflict(ctx, path, choice, j.Prefixed(m.logf)); err != nil {
		return err
	}
	n := m.countConflicts(j.ID)
	m.update(j.Name, func(s *PairStatus) { s.Conflicts = n })
	return nil
}
