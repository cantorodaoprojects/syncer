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
	"syncer/internal/trash"
	"syncer/internal/watch"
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

// PairStatus es el estado de un par.
type PairStatus struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	LastSync    int64  `json:"last_sync"` // segundos Unix de la última comprobación correcta; 0 si nunca
	LastError   string `json:"last_error"`
	LastActions int    `json:"last_actions"` // acciones realizadas en la última sincronización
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
func New(cfgPath string, logf engine.Logf) (*Manager, error) {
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
	}

	return &Manager{path: path, logf: logf, cfg: cfg, status: map[string]*PairStatus{}}, nil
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
	m.status = make(map[string]*PairStatus, len(m.cfg.Pairs))
	for _, p := range m.cfg.Pairs {
		st := &PairStatus{Name: p.Name, State: StateIdle}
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
		n, err := j.SyncOnce(ctx, false, jlog)
		if err != nil && ctx.Err() != nil {
			return nil // detenido a mitad (pausa o cambio de configuración): no es un fallo
		}
		m.update(j.Name, func(s *PairStatus) {
			s.LastActions = n
			if err != nil {
				s.State = StateError
				s.LastError = err.Error()
				return
			}
			s.State = StateIdle
			s.LastError = ""
			s.LastSync = time.Now().Unix()
		})
		return err
	}

	for {
		err := watch.Run(ctx, j.Src, debounce, onChange, jlog)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("la vigilancia terminó inesperadamente")
		}
		jlog("ERROR: %v (reintento en %s)", err, retryDelay)
		m.update(j.Name, func(s *PairStatus) {
			s.State = StateError
			s.LastError = err.Error()
		})
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryDelay):
		}
	}
}

// ---------------------------------------------------------------- papelera

func (m *Manager) jobFor(pair string) (engine.Job, error) {
	cfg := m.Config()
	for _, p := range cfg.Pairs {
		if key(p.Name) == key(pair) {
			return engine.NewJob(p, cfg.Ignore)
		}
	}
	return engine.Job{}, fmt.Errorf("no existe la carpeta %q", pair)
}

// TrashList lista lo que hay en la papelera del destino de un par.
func (m *Manager) TrashList(ctx context.Context, pair string) ([]trash.Item, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return nil, err
	}
	return trash.List(ctx, j.DstStore())
}

// TrashRestore devuelve un elemento de la papelera a la carpeta de ORIGEN del
// par (el destino es la copia; lo que quieres recuperar es tu archivo), y la
// siguiente sincronización lo copia de vuelta. Devuelve la ruta en la que quedó.
func (m *Manager) TrashRestore(ctx context.Context, pair, id string) (string, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return "", err
	}
	items, err := trash.List(ctx, j.DstStore())
	if err != nil {
		return "", err
	}
	for _, it := range items {
		if it.ID != id {
			continue
		}
		restored, err := trash.Restore(ctx, j.DstStore(), j.SrcStore(), it)
		if err != nil {
			return "", err
		}
		m.logf("[%s] Restaurado %s como %s", j.Name, it.Path, restored)
		return restored, nil
	}
	return "", fmt.Errorf("ese elemento ya no está en la papelera")
}

// TrashEmpty vacía la papelera del destino de un par y devuelve cuántas entradas había.
func (m *Manager) TrashEmpty(ctx context.Context, pair string) (int, error) {
	j, err := m.jobFor(pair)
	if err != nil {
		return 0, err
	}
	n, err := trash.Clear(ctx, j.DstStore())
	if err == nil {
		m.logf("[%s] Papelera vaciada (%d entradas)", j.Name, n)
	}
	return n, err
}
