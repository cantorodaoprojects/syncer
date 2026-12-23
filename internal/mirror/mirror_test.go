package mirror

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"syncer/internal/scan"
	"syncer/internal/store"
	"syncer/internal/trash"
)

func TestPlanCopiesMissingAndChanged(t *testing.T) {
	now := time.Now()
	src := map[string]scan.Entry{
		"dir":         {IsDir: true},
		"dir/new.txt": {Size: 3, ModTime: now},
		"same.txt":    {Size: 5, ModTime: now},
		"changed.txt": {Size: 7, ModTime: now},
	}
	dst := map[string]scan.Entry{
		"same.txt":    {Size: 5, ModTime: now.Add(time.Second)}, // dentro de la tolerancia
		"changed.txt": {Size: 9, ModTime: now},
		"extra.txt":   {Size: 1, ModTime: now},
	}

	actions, conflicts := Plan(src, dst, false)

	want := []Action{
		{CopyFile, "changed.txt"},
		{MakeDir, "dir"},
		{CopyFile, "dir/new.txt"},
	}
	if !reflect.DeepEqual(actions, want) {
		t.Errorf("acciones = %v, quería %v", actions, want)
	}
	if len(conflicts) != 0 {
		t.Errorf("conflictos = %v, quería ninguno", conflicts)
	}
}

func TestPlanDeletesExtrasChildrenFirst(t *testing.T) {
	now := time.Now()
	dst := map[string]scan.Entry{
		"old":       {IsDir: true},
		"old/x.txt": {Size: 1, ModTime: now},
	}

	actions, _ := Plan(map[string]scan.Entry{}, dst, true)
	want := []Action{{Delete, "old/x.txt"}, {Delete, "old"}}
	if !reflect.DeepEqual(actions, want) {
		t.Errorf("acciones = %v, quería %v", actions, want)
	}

	actions, _ = Plan(map[string]scan.Entry{}, dst, false)
	if len(actions) != 0 {
		t.Errorf("sin deleteExtra no debe borrar nada, pero planificó %v", actions)
	}
}

func TestPlanReportsConflictsAndSkipsTheirChildren(t *testing.T) {
	now := time.Now()
	src := map[string]scan.Entry{
		"a":   {IsDir: true},
		"a/x": {Size: 1, ModTime: now},
	}
	dst := map[string]scan.Entry{
		"a": {Size: 4, ModTime: now}, // en destino "a" es un archivo
	}

	actions, conflicts := Plan(src, dst, false)
	if !reflect.DeepEqual(conflicts, []string{"a"}) {
		t.Errorf("conflictos = %v, quería [a]", conflicts)
	}
	if len(actions) != 0 {
		t.Errorf("acciones = %v, quería ninguna", actions)
	}
}

func TestValidateRoots(t *testing.T) {
	base := t.TempDir()
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b")

	if err := ValidateRoots(a, b); err != nil {
		t.Errorf("directorios hermanos deberían ser válidos: %v", err)
	}
	if err := ValidateRoots(a, a); err == nil {
		t.Error("mismo directorio debería rechazarse")
	}
	if err := ValidateRoots(a, filepath.Join(a, "dentro")); err == nil {
		t.Error("destino dentro del origen debería rechazarse")
	}
	if err := ValidateRoots(filepath.Join(a, "dentro"), a); err == nil {
		t.Error("origen dentro del destino debería rechazarse")
	}
}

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

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSyncEndToEnd(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()

	syncOnce := func(deleteExtra bool) ([]Action, Result) {
		t.Helper()
		s, err := scan.Dir(srcRoot)
		if err != nil {
			t.Fatal(err)
		}
		d, err := scan.Dir(dstRoot)
		if err != nil {
			t.Fatal(err)
		}
		actions, _ := Plan(s, d, deleteExtra)
		res := Apply(context.Background(), store.NewLocal(srcRoot), store.NewLocal(dstRoot), actions, Options{}, func(string, ...any) {})
		if len(res.Errors) > 0 {
			t.Fatalf("errores al aplicar: %v", res.Errors)
		}
		return actions, res
	}

	write(t, srcRoot, "a.txt", "uno")
	write(t, srcRoot, "sub/b.txt", "dos")

	// 1) Primera sincronización: copia todo.
	syncOnce(false)
	if got := read(t, dstRoot, "a.txt"); got != "uno" {
		t.Errorf("a.txt = %q", got)
	}
	if got := read(t, dstRoot, "sub/b.txt"); got != "dos" {
		t.Errorf("sub/b.txt = %q", got)
	}

	// 2) Segunda vez: no debe haber nada que hacer.
	if actions, _ := syncOnce(false); len(actions) != 0 {
		t.Errorf("la segunda sincronización debería estar vacía, pero hizo %v", actions)
	}

	// 3) Cambio en el origen: se vuelve a copiar solo ese archivo.
	write(t, srcRoot, "a.txt", "uno-modificado")
	actions, _ := syncOnce(false)
	if !reflect.DeepEqual(actions, []Action{{CopyFile, "a.txt"}}) {
		t.Errorf("acciones = %v, quería solo COPY a.txt", actions)
	}
	if got := read(t, dstRoot, "a.txt"); got != "uno-modificado" {
		t.Errorf("a.txt = %q", got)
	}

	// 4) Borrado en el origen: sin deleteExtra se conserva en el destino...
	if err := os.Remove(filepath.Join(srcRoot, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	syncOnce(false)
	if _, err := os.Stat(filepath.Join(dstRoot, "sub", "b.txt")); err != nil {
		t.Errorf("sub/b.txt debería seguir en el destino: %v", err)
	}
	// ...y con deleteExtra desaparece.
	syncOnce(true)
	if _, err := os.Stat(filepath.Join(dstRoot, "sub", "b.txt")); !os.IsNotExist(err) {
		t.Errorf("sub/b.txt debería haberse borrado del destino, err = %v", err)
	}
}

// ---------------------------------------------------------------- papelera

func noLog(string, ...any) {}

func trashOpts() Options {
	now := time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)
	return Options{Trash: true, Now: func() time.Time { return now }}
}

func TestApplyMovesDeletedFilesToTrash(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, dstRoot, "old/x.txt", "hola")
	dst := store.NewLocal(dstRoot)

	actions := []Action{{Delete, "old/x.txt"}, {Delete, "old"}}
	res := Apply(context.Background(), store.NewLocal(srcRoot), dst, actions, trashOpts(), noLog)
	if len(res.Errors) > 0 {
		t.Fatalf("errores: %v", res.Errors)
	}

	items, err := trash.List(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Path != "old/x.txt" || items[0].Kind != trash.KindDeleted {
		t.Fatalf("papelera inesperada: %+v", items)
	}
	if got := read(t, dstRoot, ".syncer/"+items[0].ID); got != "hola" {
		t.Errorf("contenido en la papelera = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "old")); !os.IsNotExist(err) {
		t.Errorf("la carpeta vacía debería haberse borrado, err = %v", err)
	}
}

func TestApplyKeepsPreviousVersionOnOverwrite(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, srcRoot, "a.txt", "nuevo")
	write(t, dstRoot, "a.txt", "viejo")
	dst := store.NewLocal(dstRoot)

	res := Apply(context.Background(), store.NewLocal(srcRoot), dst, []Action{{CopyFile, "a.txt"}}, trashOpts(), noLog)
	if len(res.Errors) > 0 {
		t.Fatalf("errores: %v", res.Errors)
	}
	if got := read(t, dstRoot, "a.txt"); got != "nuevo" {
		t.Errorf("a.txt = %q, quería %q", got, "nuevo")
	}

	items, err := trash.List(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != trash.KindVersions || items[0].Path != "a.txt" {
		t.Fatalf("papelera inesperada: %+v", items)
	}
	if got := read(t, dstRoot, ".syncer/"+items[0].ID); got != "viejo" {
		t.Errorf("la versión anterior = %q, quería %q", got, "viejo")
	}
}

func TestApplyWithoutTrashDeletesForGood(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, dstRoot, "x.txt", "hola")
	dst := store.NewLocal(dstRoot)

	Apply(context.Background(), store.NewLocal(srcRoot), dst, []Action{{Delete, "x.txt"}}, Options{}, noLog)
	if _, err := os.Stat(filepath.Join(dstRoot, ".syncer")); !os.IsNotExist(err) {
		t.Errorf("sin papelera no debería crearse .syncer, err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "x.txt")); !os.IsNotExist(err) {
		t.Errorf("x.txt debería haberse borrado, err = %v", err)
	}
}

func TestApplyDoesNotTouchDestinationWhenSourceIsMissing(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, dstRoot, "a.txt", "viejo") // el origen no tiene a.txt
	dst := store.NewLocal(dstRoot)

	res := Apply(context.Background(), store.NewLocal(srcRoot), dst, []Action{{CopyFile, "a.txt"}}, trashOpts(), noLog)
	if len(res.Errors) != 1 {
		t.Fatalf("debería haber 1 error, hay %v", res.Errors)
	}
	if got := read(t, dstRoot, "a.txt"); got != "viejo" {
		t.Errorf("a.txt = %q, no debería haberse tocado", got)
	}
	if items, _ := trash.List(context.Background(), dst); len(items) != 0 {
		t.Errorf("no debería haber nada en la papelera: %+v", items)
	}
}

// failingPut es un almacén cuyas escrituras siempre fallan.
type failingPut struct{ store.Store }

func (failingPut) Put(context.Context, string, io.Reader, store.Entry) (store.Entry, error) {
	return store.Entry{}, errors.New("disco lleno")
}

func TestApplyRestoresPreviousVersionWhenWriteFails(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, srcRoot, "a.txt", "nuevo")
	write(t, dstRoot, "a.txt", "viejo")
	dst := failingPut{store.NewLocal(dstRoot)}

	res := Apply(context.Background(), store.NewLocal(srcRoot), dst, []Action{{CopyFile, "a.txt"}}, trashOpts(), noLog)
	if len(res.Errors) != 1 {
		t.Fatalf("debería haber 1 error, hay %v", res.Errors)
	}
	if got := read(t, dstRoot, "a.txt"); got != "viejo" {
		t.Errorf("a.txt = %q: el archivo anterior debería haberse devuelto a su sitio", got)
	}
	if items, _ := trash.List(context.Background(), store.NewLocal(dstRoot)); len(items) != 0 {
		t.Errorf("la versión devuelta ya no debería estar en la papelera: %+v", items)
	}
}

func TestApplySkipsTheTrashForEmptyFiles(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	write(t, dstRoot, "Nuevo documento.docx", "") // vacío: se borra sin más
	write(t, dstRoot, "vacio.txt", "")            // vacío: se sobrescribe sin guardar nada
	write(t, srcRoot, "vacio.txt", "ya con contenido")
	write(t, dstRoot, "con-contenido.txt", "algo")
	dst := store.NewLocal(dstRoot)

	actions := []Action{{CopyFile, "vacio.txt"}, {Delete, "Nuevo documento.docx"}, {Delete, "con-contenido.txt"}}
	res := Apply(context.Background(), store.NewLocal(srcRoot), dst, actions, trashOpts(), noLog)
	if len(res.Errors) > 0 {
		t.Fatalf("errores: %v", res.Errors)
	}

	items, err := trash.List(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Path != "con-contenido.txt" {
		t.Errorf("solo el archivo con contenido debería ir a la papelera: %+v", items)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, "Nuevo documento.docx")); !os.IsNotExist(err) {
		t.Errorf("el archivo vacío debería haberse borrado, err = %v", err)
	}
	if got := read(t, dstRoot, "vacio.txt"); got != "ya con contenido" {
		t.Errorf("vacio.txt = %q", got)
	}
}
