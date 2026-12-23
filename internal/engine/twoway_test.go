package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"syncer/internal/config"
	"syncer/internal/state"
	"syncer/internal/store"
	"syncer/internal/trash"
)

var base0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

func writeAt(t *testing.T, root, rel, content string, mt time.Time) {
	t.Helper()
	write(t, root, rel, content)
	if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(rel)), mt, mt); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("leyendo %s: %v", rel, err)
	}
	return string(b)
}

func newTwoWayJob(t *testing.T, conflict string) (Job, string, string, *state.DB) {
	t.Helper()
	src, dst := t.TempDir(), t.TempDir()
	db, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	job, err := NewJob(config.Pair{ID: "p1", Name: "t", Source: src, Destination: dst, Mode: config.ModeTwoWay, Conflict: conflict}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return job.WithTrash(trash.Policy{}).WithState(db), src, dst, db
}

func runOnce(t *testing.T, job Job) int {
	t.Helper()
	n, err := job.SyncOnce(context.Background(), false, noLog)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func conflictCopies(t *testing.T, root string) []string {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "f (conflicto ") {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestTwoWayFirstSyncMergesBothSides(t *testing.T) {
	job, src, dst, db := newTwoWayJob(t, "")
	writeAt(t, src, "a.txt", "A", base0)
	writeAt(t, dst, "b.txt", "B", base0)

	runOnce(t, job)
	for _, root := range []string{src, dst} {
		if readFile(t, root, "a.txt") != "A" || readFile(t, root, "b.txt") != "B" {
			t.Errorf("las dos carpetas deberían tener a.txt y b.txt")
		}
	}
	if base, err := db.ListBase(context.Background(), "p1"); err != nil || len(base) != 2 {
		t.Errorf("la base debería tener 2 archivos: %v, %v", base, err)
	}
	if n := runOnce(t, job); n != 0 {
		t.Errorf("la segunda pasada no debería hacer nada, planificó %d acciones", n)
	}
}

func TestTwoWayPropagatesEditsAndDeletes(t *testing.T) {
	job, src, dst, db := newTwoWayJob(t, "")
	writeAt(t, src, "a.txt", "uno", base0)
	writeAt(t, src, "b.txt", "uno", base0)
	runOnce(t, job)

	// Cada lado edita un archivo distinto.
	writeAt(t, src, "a.txt", "nuevo en el origen", base0.Add(time.Minute))
	writeAt(t, dst, "b.txt", "nuevo en el destino!", base0.Add(time.Minute))
	runOnce(t, job)
	if got := readFile(t, dst, "a.txt"); got != "nuevo en el origen" {
		t.Errorf("destino a.txt = %q", got)
	}
	if got := readFile(t, src, "b.txt"); got != "nuevo en el destino!" {
		t.Errorf("origen b.txt = %q", got)
	}

	// Borrar en el origen se propaga al destino, pasando por su papelera.
	if err := os.Remove(filepath.Join(src, "a.txt")); err != nil {
		t.Fatal(err)
	}
	runOnce(t, job)
	if exists(dst, "a.txt") {
		t.Error("a.txt debería haberse borrado del destino")
	}
	items, err := trash.List(context.Background(), store.NewLocal(dst))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		if it.Path == "a.txt" && it.Kind == trash.KindDeleted {
			found = true
		}
	}
	if !found {
		t.Errorf("a.txt debería estar en la papelera del destino: %+v", items)
	}
	if base, _ := db.ListBase(context.Background(), "p1"); base["a.txt"].Path != "" {
		t.Error("a.txt ya no debería estar en la base")
	}
}

func TestTwoWayConflictKeepsBothVersions(t *testing.T) {
	job, src, dst, _ := newTwoWayJob(t, "keep_both")
	writeAt(t, src, "f.txt", "base", base0)
	writeAt(t, dst, "f.txt", "base", base0)
	runOnce(t, job)

	writeAt(t, src, "f.txt", "versión del origen", base0.Add(time.Minute))
	writeAt(t, dst, "f.txt", "versión del destino, más larga", base0.Add(2*time.Minute)) // la más reciente
	runOnce(t, job)

	for _, root := range []string{src, dst} {
		if got := readFile(t, root, "f.txt"); got != "versión del destino, más larga" {
			t.Errorf("%s: f.txt = %q: debería quedarse la más reciente", root, got)
		}
		copies := conflictCopies(t, root)
		if len(copies) != 1 {
			t.Fatalf("%s: debería haber una copia de conflicto, hay %v", root, copies)
		}
		if got := readFile(t, root, copies[0]); got != "versión del origen" {
			t.Errorf("%s: la copia de conflicto = %q", root, got)
		}
	}
	if n := runOnce(t, job); n != 0 {
		t.Errorf("tras resolver el conflicto no debería quedar nada por hacer, planificó %d", n)
	}
}

func TestTwoWayAskLeavesBothUntouched(t *testing.T) {
	job, src, dst, _ := newTwoWayJob(t, "ask")
	writeAt(t, src, "f.txt", "base", base0)
	writeAt(t, dst, "f.txt", "base", base0)
	runOnce(t, job)

	writeAt(t, src, "f.txt", "cambio A", base0.Add(time.Minute))
	writeAt(t, dst, "f.txt", "cambio B distinto", base0.Add(2*time.Minute))
	runOnce(t, job)

	if readFile(t, src, "f.txt") != "cambio A" || readFile(t, dst, "f.txt") != "cambio B distinto" {
		t.Error("con la política «preguntar» no se debe tocar ninguna de las dos versiones")
	}
}

func TestTwoWayStopsIfAFolderDisappears(t *testing.T) {
	job, src, dst, _ := newTwoWayJob(t, "")
	writeAt(t, src, "a.txt", "contenido", base0)
	runOnce(t, job)

	if err := os.RemoveAll(dst); err != nil { // p. ej., un disco desconectado
		t.Fatal(err)
	}
	if _, err := job.SyncOnce(context.Background(), false, noLog); err == nil {
		t.Error("con el destino desaparecido debería dar error")
	}
	if !exists(src, "a.txt") {
		t.Error("el origen no debe perder nada")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("el destino no debería recrearse, err = %v", err)
	}
}

func TestTwoWayNeedsTheStateDatabase(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	job, err := NewJob(config.Pair{ID: "p1", Name: "t", Source: src, Destination: dst, Mode: config.ModeTwoWay}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := job.SyncOnce(context.Background(), false, noLog); err == nil {
		t.Error("sin base de datos de estado debería dar error")
	}
}

func TestTwoWayWatchesBothFolders(t *testing.T) {
	job, src, dst, _ := newTwoWayJob(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- job.Watch(ctx, 50*time.Millisecond, noLog) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("Watch no terminó tras cancelar el contexto")
		}
	})

	writeAt(t, src, "desde-origen.txt", "1", base0)
	eventually(t, "archivo del origen en el destino", func() bool { return exists(dst, "desde-origen.txt") })

	writeAt(t, dst, "desde-destino.txt", "2", base0)
	eventually(t, "archivo del destino en el origen", func() bool { return exists(src, "desde-destino.txt") })
}

func listConflicts(t *testing.T, db *state.DB) []state.Conflict {
	t.Helper()
	list, err := db.ListConflicts(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// makeAskConflict deja el archivo f.txt cambiado de forma distinta en los dos lados.
func makeAskConflict(t *testing.T, job Job, src, dst string) {
	t.Helper()
	writeAt(t, src, "f.txt", "base", base0)
	writeAt(t, dst, "f.txt", "base", base0)
	runOnce(t, job)
	writeAt(t, src, "f.txt", "cambio A", base0.Add(time.Minute))
	writeAt(t, dst, "f.txt", "cambio B distinto", base0.Add(2*time.Minute))
}

func TestTwoWayAskPersistsTheConflictAndItCanBeResolved(t *testing.T) {
	job, src, dst, db := newTwoWayJob(t, "ask")
	makeAskConflict(t, job, src, dst)

	runOnce(t, job)
	runOnce(t, job) // una segunda pasada no lo duplica
	list := listConflicts(t, db)
	if len(list) != 1 || list[0].Path != "f.txt" || list[0].Kind != state.ConflictContent || list[0].AInfo == "" || list[0].BInfo == "" {
		t.Fatalf("conflictos guardados: %+v", list)
	}

	if err := job.ResolveConflict(context.Background(), "f.txt", "b", noLog); err != nil {
		t.Fatal(err)
	}
	if readFile(t, src, "f.txt") != "cambio B distinto" || readFile(t, dst, "f.txt") != "cambio B distinto" {
		t.Error("tras elegir el destino, las dos carpetas deberían tener su versión")
	}
	if list := listConflicts(t, db); len(list) != 0 {
		t.Errorf("el conflicto debería haberse borrado: %+v", list)
	}
	if n := runOnce(t, job); n != 0 {
		t.Errorf("tras resolver no debería quedar nada por hacer, planificó %d", n)
	}
	if base, _ := db.ListBase(context.Background(), "p1"); base["f.txt"].B.Size != int64(len("cambio B distinto")) {
		t.Errorf("la base debería recoger la versión elegida: %+v", base["f.txt"])
	}
}

func TestResolveConflictKeepingBoth(t *testing.T) {
	job, src, dst, db := newTwoWayJob(t, "ask")
	makeAskConflict(t, job, src, dst)
	runOnce(t, job)

	if err := job.ResolveConflict(context.Background(), "f.txt", "both", noLog); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{src, dst} {
		if got := readFile(t, root, "f.txt"); got != "cambio B distinto" {
			t.Errorf("%s: f.txt = %q, debería quedarse la más reciente", root, got)
		}
		copies := conflictCopies(t, root)
		if len(copies) != 1 || readFile(t, root, copies[0]) != "cambio A" {
			t.Errorf("%s: debería haber una copia de conflicto con la versión antigua: %v", root, copies)
		}
	}
	if list := listConflicts(t, db); len(list) != 0 {
		t.Errorf("el conflicto debería haberse borrado: %+v", list)
	}
}

func TestResolveConflictRejectsBadInput(t *testing.T) {
	job, src, dst, _ := newTwoWayJob(t, "ask")
	makeAskConflict(t, job, src, dst)
	runOnce(t, job)

	if err := job.ResolveConflict(context.Background(), "f.txt", "raro", noLog); err == nil {
		t.Error("una opción desconocida debería dar error")
	}
	if err := job.ResolveConflict(context.Background(), "no-existe.txt", "a", noLog); err == nil {
		t.Error("un archivo que no existe debería dar error")
	}
	if readFile(t, src, "f.txt") != "cambio A" || readFile(t, dst, "f.txt") != "cambio B distinto" {
		t.Error("los errores no deben tocar los archivos")
	}
}

func TestTypeConflictIsStoredButNotResolvableFromHere(t *testing.T) {
	job, src, dst, db := newTwoWayJob(t, "")
	write(t, src, "x", "soy un archivo")
	if err := os.MkdirAll(filepath.Join(dst, "x"), 0o755); err != nil {
		t.Fatal(err)
	}

	runOnce(t, job)
	list := listConflicts(t, db)
	if len(list) != 1 || list[0].Kind != state.ConflictType {
		t.Fatalf("debería haber un conflicto de tipo: %+v", list)
	}
	if err := job.ResolveConflict(context.Background(), "x", "a", noLog); err == nil {
		t.Error("un conflicto archivo/carpeta no se resuelve desde aquí")
	}
}
