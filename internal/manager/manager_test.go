package manager

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"syncer/internal/config"
)

func noLog(string, ...any) {}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("tiempo agotado esperando: %s", what)
}

// newTestManager crea un Manager con una configuración temporal. El Manager
// se detiene solo al terminar el test.
func newTestManager(t *testing.T, pairs ...config.Pair) *Manager {
	t.Helper()
	cfg := config.Default()
	cfg.DebounceMs = 50
	cfg.Pairs = pairs
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return m
}

func TestNewCreatesDefaultConfigWhenMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json")
	m, err := New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("debería haberse creado %s: %v", path, err)
	}
	if n := len(m.Config().Pairs); n != 0 {
		t.Errorf("la configuración inicial no debería tener pares, tiene %d", n)
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.State != StateIdle || len(st.Pairs) != 0 {
		t.Errorf("estado = %+v, quería idle sin pares", st)
	}
}

func TestSyncsAndReportsStatus(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "hola")
	m := newTestManager(t, config.Pair{Name: "p", Source: src, Destination: dst})

	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "archivo copiado", func() bool { return exists(dst, "a.txt") })
	eventually(t, "estado al día con fecha de sincronización", func() bool {
		st := m.Status()
		return st.State == StateIdle && len(st.Pairs) == 1 && st.Pairs[0].LastSync > 0
	})
}

func TestPauseStopsSyncingAndResumeCatchesUp(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "uno")
	m := newTestManager(t, config.Pair{Name: "p", Source: src, Destination: dst})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "primer archivo copiado", func() bool { return exists(dst, "a.txt") })

	m.Pause()
	if st := m.Status(); !st.Paused || st.State != StatePaused {
		t.Errorf("estado en pausa = %+v", st)
	}

	write(t, src, "b.txt", "dos")
	time.Sleep(500 * time.Millisecond)
	if exists(dst, "b.txt") {
		t.Fatal("en pausa no debería sincronizarse nada")
	}

	if err := m.Resume(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "archivo creado durante la pausa", func() bool { return exists(dst, "b.txt") })
	if st := m.Status(); st.Paused {
		t.Errorf("tras reanudar no debería estar en pausa: %+v", st)
	}
}

func TestApplyAddsPairAndPersists(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "hola")
	m := newTestManager(t) // sin pares
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}

	cfg := m.Config()
	cfg.Pairs = []config.Pair{{Name: "nuevo", Source: src, Destination: dst}}
	if err := m.Apply(cfg); err != nil {
		t.Fatal(err)
	}
	eventually(t, "archivo copiado tras aplicar", func() bool { return exists(dst, "a.txt") })

	saved, err := config.Load(m.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Pairs) != 1 || saved.Pairs[0].Name != "nuevo" {
		t.Errorf("config guardada = %+v", saved.Pairs)
	}

	// Una configuración no válida se rechaza y no cambia nada.
	bad := m.Config()
	bad.Pairs = append(append([]config.Pair(nil), bad.Pairs...), config.Pair{Name: "malo", Source: "relativa", Destination: dst})
	if err := m.Apply(bad); err == nil {
		t.Error("una configuración no válida debería dar error")
	}
	if n := len(m.Config().Pairs); n != 1 {
		t.Errorf("tras el rechazo debería seguir habiendo 1 par, hay %d", n)
	}
}

func TestMissingSourceReportsErrorAndRecovers(t *testing.T) {
	old := retryDelay
	retryDelay = 100 * time.Millisecond
	defer func() { retryDelay = old }()

	base := t.TempDir()
	src := filepath.Join(base, "origen-que-aun-no-existe")
	dst := t.TempDir()
	m := newTestManager(t, config.Pair{Name: "p", Source: src, Destination: dst})
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}

	eventually(t, "estado de error", func() bool {
		st := m.Status()
		return st.State == StateError && st.Pairs[0].LastError != ""
	})

	write(t, src, "a.txt", "ya existe")
	eventually(t, "recuperación y copia", func() bool { return exists(dst, "a.txt") })
	eventually(t, "estado al día", func() bool { return m.Status().State == StateIdle })
}
