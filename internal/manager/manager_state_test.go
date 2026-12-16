package manager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"syncer/internal/config"
	"syncer/internal/state"
)

func TestNewAssignsPairIDsAndPersistsThem(t *testing.T) {
	base := t.TempDir()
	// Una configuración «antigua»: sin identificadores.
	old := config.Config{
		Version:    1,
		DebounceMs: 50,
		Pairs:      []config.Pair{{Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d")}},
	}
	raw, err := json.MarshalIndent(old, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "config.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	id := m.Config().Pairs[0].ID
	if id == "" {
		t.Fatal("el par debería tener identificador")
	}

	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Pairs[0].ID != id {
		t.Errorf("el identificador debería haberse guardado en el fichero: %q", saved.Pairs[0].ID)
	}

	m2, err := New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	if got := m2.Config().Pairs[0].ID; got != id {
		t.Errorf("tras reabrir, el identificador cambió: %q → %q", id, got)
	}
}

func TestStatePersistsLastSyncAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "hola")

	cfg := config.Default()
	cfg.DebounceMs = 50
	cfg.Pairs = []config.Pair{{Name: "p", Source: src, Destination: dst}}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "state.db")

	m1, err := New(path, noLog, WithStatePath(statePath))
	if err != nil {
		t.Fatal(err)
	}
	if err := m1.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "primera sincronización", func() bool {
		st := m1.Status()
		return len(st.Pairs) == 1 && st.Pairs[0].LastSync > 0
	})
	id := m1.Config().Pairs[0].ID
	m1.Close()

	// Lo que quedó guardado en la base de datos.
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	run, ok, err := db.GetRun(ctx, id)
	db.Close()
	if err != nil || !ok || run.LastSync.IsZero() {
		t.Fatalf("GetRun: %+v ok=%v err=%v", run, ok, err)
	}

	// Segundo arranque con el par pausado (para que no se sincronice y sobrescriba la fecha):
	// el estado de la ejecución anterior se sigue viendo.
	saved, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	saved.Pairs[0].Paused = true
	if err := config.Save(path, saved); err != nil {
		t.Fatal(err)
	}
	m2, err := New(path, noLog, WithStatePath(statePath))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	if err := m2.Start(); err != nil {
		t.Fatal(err)
	}
	st := m2.Status()
	if len(st.Pairs) != 1 || st.Pairs[0].LastSync != run.LastSync.Unix() {
		t.Errorf("la última comprobación debería recordarse: %+v (guardada: %v)", st.Pairs, run.LastSync)
	}
	if st.Pairs[0].State != StatePaused {
		t.Errorf("el par debería seguir pausado: %+v", st.Pairs[0])
	}
}

func TestApplyPrunesStateOfRemovedPairs(t *testing.T) {
	ctx := context.Background()
	src1, dst1 := t.TempDir(), t.TempDir()
	src2, dst2 := t.TempDir(), t.TempDir()
	write(t, src1, "a.txt", "1")
	write(t, src2, "b.txt", "2")

	cfg := config.Default()
	cfg.DebounceMs = 50
	cfg.Pairs = []config.Pair{
		{Name: "p1", Source: src1, Destination: dst1},
		{Name: "p2", Source: src2, Destination: dst2},
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	m, err := New(path, noLog, WithStatePath(filepath.Join(t.TempDir(), "state.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "las dos carpetas sincronizadas", func() bool { return exists(dst1, "a.txt") && exists(dst2, "b.txt") })
	eventually(t, "estado guardado de las dos", func() bool {
		runs, err := m.db.ListRuns(ctx)
		return err == nil && len(runs) == 2
	})

	current := m.Config()
	id1, id2 := current.Pairs[0].ID, current.Pairs[1].ID
	current.Pairs = []config.Pair{current.Pairs[0]} // se quita p2
	if err := m.Apply(current); err != nil {
		t.Fatal(err)
	}

	runs, err := m.db.ListRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := runs[id2]; ok {
		t.Error("el estado del par quitado debería haberse borrado")
	}
	if _, ok := runs[id1]; !ok {
		t.Error("el estado del par que sigue debería conservarse")
	}
}

func TestCorruptStateDoesNotStopTheManager(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.db")
	if err := os.WriteFile(statePath, []byte(strings.Repeat("esto no es una base de datos ", 200)), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	m, err := New(cfgPath, noLog, WithStatePath(statePath))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)

	if m.db == nil {
		t.Fatal("debería haberse creado una base de datos nueva")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if strings.Contains(e.Name(), ".corrupta-") {
			found = true
		}
	}
	if !found {
		t.Error("el fichero dañado debería haberse apartado con la extensión .corrupta-")
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
}
