package state

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var bg = context.Background()

func openTemp(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "state.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, path
}

func rec(path string) Record {
	return Record{
		Path: path,
		A:    Side{Size: 10, MTime: time.Date(2026, 12, 15, 10, 0, 0, 123456789, time.UTC), Hash: "h1"},
		B:    Side{Size: 10, MTime: time.Date(2026, 12, 15, 10, 0, 1, 0, time.UTC), Version: "etag-1"},
		SyncedAt: time.Date(2026, 12, 15, 10, 0, 2, 0, time.UTC),
	}
}

func sameRecord(a, b Record) bool {
	side := func(x, y Side) bool {
		return x.Size == y.Size && x.MTime.Equal(y.MTime) && x.Version == y.Version && x.Hash == y.Hash
	}
	return a.Path == b.Path && a.IsDir == b.IsDir && side(a.A, b.A) && side(a.B, b.B) && a.SyncedAt.Equal(b.SyncedAt)
}

func version(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestOpenCreatesFileAndMigrates(t *testing.T) {
	db, path := openTemp(t)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("debería existir %s: %v", path, err)
	}
	if v := version(t, db.sql); v != len(migrations) {
		t.Errorf("versión del esquema = %d, quería %d", v, len(migrations))
	}
}

func TestReopenKeepsData(t *testing.T) {
	db, path := openTemp(t)
	if err := db.PutBase(bg, "p1", []Record{rec("a.txt")}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	got, err := db2.ListBase(bg, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := got["a.txt"]; !ok || !sameRecord(r, rec("a.txt")) {
		t.Errorf("tras reabrir: %+v", got)
	}
}

func TestBaseRoundTripUpsertDeleteAndIsolation(t *testing.T) {
	db, _ := openTemp(t)

	if err := db.PutBase(bg, "p1", []Record{rec("a.txt"), rec("dir/b.txt")}); err != nil {
		t.Fatal(err)
	}
	got, err := db.ListBase(bg, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !sameRecord(got["a.txt"], rec("a.txt")) || !sameRecord(got["dir/b.txt"], rec("dir/b.txt")) {
		t.Fatalf("lista inesperada: %+v", got)
	}

	// Actualizar uno existente.
	changed := rec("a.txt")
	changed.A.Size = 99
	changed.IsDir = false
	if err := db.PutBase(bg, "p1", []Record{changed}); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListBase(bg, "p1")
	if len(got) != 2 || got["a.txt"].A.Size != 99 {
		t.Errorf("la actualización no se aplicó: %+v", got)
	}

	// Otro par no se mezcla.
	if err := db.PutBase(bg, "p2", []Record{rec("a.txt")}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteBase(bg, "p1", []string{"a.txt"}); err != nil {
		t.Fatal(err)
	}
	got, _ = db.ListBase(bg, "p1")
	if len(got) != 1 || got["dir/b.txt"].Path == "" {
		t.Errorf("tras borrar a.txt de p1: %+v", got)
	}
	if other, _ := db.ListBase(bg, "p2"); len(other) != 1 {
		t.Errorf("p2 no debería haber cambiado: %+v", other)
	}

	if err := db.ClearBase(bg, "p1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ListBase(bg, "p1"); len(got) != 0 {
		t.Errorf("p1 debería estar vacío: %+v", got)
	}
	if other, _ := db.ListBase(bg, "p2"); len(other) != 1 {
		t.Errorf("vaciar p1 no debe tocar p2: %+v", other)
	}
}

func TestBaseKeepsDirsAndZeroTimes(t *testing.T) {
	db, _ := openTemp(t)
	r := Record{Path: "carpeta", IsDir: true} // todo a cero
	if err := db.PutBase(bg, "p", []Record{r}); err != nil {
		t.Fatal(err)
	}
	got, err := db.ListBase(bg, "p")
	if err != nil {
		t.Fatal(err)
	}
	if g := got["carpeta"]; !g.IsDir || !g.A.MTime.IsZero() || !g.SyncedAt.IsZero() {
		t.Errorf("registro inesperado: %+v", g)
	}
}

func TestRuns(t *testing.T) {
	db, _ := openTemp(t)

	if _, ok, err := db.GetRun(bg, "nada"); err != nil || ok {
		t.Errorf("un par sin datos: ok=%v err=%v", ok, err)
	}

	when := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	if err := db.PutRun(bg, "p1", Run{LastSync: when, LastActions: 3, LastError: "algo falló"}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := db.GetRun(bg, "p1")
	if err != nil || !ok {
		t.Fatalf("GetRun: ok=%v err=%v", ok, err)
	}
	if !r.LastSync.Equal(when) || r.LastActions != 3 || r.LastError != "algo falló" {
		t.Errorf("run = %+v", r)
	}

	// Actualizar y comprobar que «nunca» se conserva como hora cero.
	if err := db.PutRun(bg, "p1", Run{}); err != nil {
		t.Fatal(err)
	}
	if err := db.PutRun(bg, "p2", Run{LastSync: when}); err != nil {
		t.Fatal(err)
	}
	all, err := db.ListRuns(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || !all["p1"].LastSync.IsZero() || all["p1"].LastError != "" || !all["p2"].LastSync.Equal(when) {
		t.Errorf("runs = %+v", all)
	}
}

func TestPrunePairs(t *testing.T) {
	db, _ := openTemp(t)
	for _, p := range []string{"p1", "p2", "p3"} {
		if err := db.PutBase(bg, p, []Record{rec("a.txt")}); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"p1", "p2"} {
		if err := db.PutRun(bg, p, Run{LastActions: 1}); err != nil {
			t.Fatal(err)
		}
	}

	n, err := db.PrunePairs(bg, []string{"p1"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 { // base de p2 y p3, y el run de p2
		t.Errorf("se borraron %d filas, quería 3", n)
	}
	if b, _ := db.ListBase(bg, "p1"); len(b) != 1 {
		t.Error("p1 debería conservarse")
	}
	if runs, _ := db.ListRuns(bg); len(runs) != 1 {
		t.Errorf("runs = %+v", runs)
	}

	if _, err := db.PrunePairs(bg, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := db.ListBase(bg, "p1"); len(b) != 0 {
		t.Error("con keep vacío se borra todo")
	}
}

func TestMigrateSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	steps1 := [][]string{{"CREATE TABLE a (x INTEGER)"}}
	steps2 := [][]string{steps1[0], {"CREATE TABLE b (y INTEGER)", "INSERT INTO a (x) VALUES (7)"}}

	if err := migrate(bg, db, steps1); err != nil {
		t.Fatal(err)
	}
	if v := version(t, db); v != 1 {
		t.Fatalf("versión = %d, quería 1", v)
	}
	if err := migrate(bg, db, steps2); err != nil {
		t.Fatal(err)
	}
	if v := version(t, db); v != 2 {
		t.Fatalf("versión = %d, quería 2", v)
	}
	// Repetir no hace nada (no vuelve a insertar).
	if err := migrate(bg, db, steps2); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM a").Scan(&n); err != nil || n != 1 {
		t.Errorf("filas en a = %d, err = %v, quería 1", n, err)
	}

	// Una base más nueva que el programa se rechaza.
	if err := migrate(bg, db, steps1); !errors.Is(err, ErrTooNew) {
		t.Errorf("err = %v, quería ErrTooNew", err)
	}

	// Un paso que falla no deja nada a medias.
	bad := [][]string{steps2[0], steps2[1], {"CREATE TABLE c (z INTEGER)", "ESTO NO ES SQL"}}
	if err := migrate(bg, db, bad); err == nil {
		t.Fatal("un paso con SQL no válido debería fallar")
	}
	if v := version(t, db); v != 2 {
		t.Errorf("tras el fallo la versión debería seguir en 2, es %d", v)
	}
	if _, err := db.Exec("SELECT count(*) FROM c"); err == nil {
		t.Error("la tabla c no debería existir tras el fallo")
	}
}

func TestOpenOrRecoverMovesCorruptFileAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	if err := os.WriteFile(path, bytes.Repeat([]byte("basura que no es SQLite "), 300), 0o644); err != nil {
		t.Fatal(err)
	}

	db, aside, err := OpenOrRecover(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if aside == "" || !strings.Contains(aside, ".corrupta-") {
		t.Fatalf("debería haber apartado el fichero dañado, aside = %q", aside)
	}
	if _, err := os.Stat(aside); err != nil {
		t.Errorf("el fichero apartado debería existir: %v", err)
	}
	if err := db.PutRun(bg, "p", Run{LastActions: 1}); err != nil {
		t.Errorf("la base nueva debería funcionar: %v", err)
	}
}

func TestOpenOrRecoverNeverTouchesNewerDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.sql.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if _, aside, err := OpenOrRecover(path); !errors.Is(err, ErrTooNew) || aside != "" {
		t.Errorf("err = %v, aside = %q: una base más nueva no se debe apartar", err, aside)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("el fichero original debería seguir en su sitio: %v", err)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	p, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, filepath.Join("syncer", "state.db")) {
		t.Errorf("ruta inesperada: %s", p)
	}
}
