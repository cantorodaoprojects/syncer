// Package storetest contiene la batería de pruebas que debe superar cualquier
// implementación de store.Store (local, WebDAV...). Si un almacén nuevo pasa
// esta batería, el motor puede usarlo sin saber qué hay detrás.
package storetest

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"time"

	"syncer/internal/store"
)

// Factory devuelve un almacén vacío y limpio para cada prueba. La raíz puede
// no existir todavía: la batería llama primero a EnsureRoot.
type Factory func(t *testing.T) store.Store

var bg = context.Background()

// Run ejecuta toda la batería contra los almacenes que cree newStore.
func Run(t *testing.T, newStore Factory) {
	t.Helper()
	cases := []struct {
		name string
		fn   func(t *testing.T, s store.Store)
	}{
		{"lista vacía", testEmptyList},
		{"EnsureRoot es idempotente", testEnsureRootIdempotent},
		{"Mkdir crea carpetas anidadas", testMkdirNested},
		{"Put y Open", testPutOpenRoundTrip},
		{"Put sobrescribe sin dejar restos", testPutOverwrite},
		{"Delete", testDelete},
		{"Open de algo que no existe", testOpenMissing},
		{"rutas no válidas", testInvalidPaths},
		{"List respeta ignore", testListIgnore},
		{"nombres con caracteres especiales", testSpecialNames},
		{"contexto cancelado", testCanceledContext},
		{"Stat", testStat},
		{"Move", testMove},
		{"ListDir", testListDir},
		{"List oculta la carpeta reservada .syncer", testReservedDirHidden},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			if err := s.EnsureRoot(bg); err != nil {
				t.Fatalf("EnsureRoot: %v", err)
			}
			tc.fn(t, s)
		})
	}
}

// ---------------------------------------------------------------- ayudas

func put(t *testing.T, s store.Store, p, content string) store.Entry {
	t.Helper()
	e, err := s.Put(bg, p, strings.NewReader(content), store.Entry{
		Size: int64(len(content)), ModTime: time.Now(), Mode: 0o644,
	})
	if err != nil {
		t.Fatalf("Put(%q): %v", p, err)
	}
	return e
}

func read(t *testing.T, s store.Store, p string) string {
	t.Helper()
	rc, _, err := s.Open(bg, p)
	if err != nil {
		t.Fatalf("Open(%q): %v", p, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("leyendo %q: %v", p, err)
	}
	return string(b)
}

func list(t *testing.T, s store.Store, ignore store.IgnoreFunc) map[string]store.Entry {
	t.Helper()
	m, err := s.List(bg, ignore)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return m
}

// cancelingReader cancela el contexto en la primera lectura y sigue dando datos.
type cancelingReader struct {
	cancel context.CancelFunc
	n      int
}

func (r *cancelingReader) Read(p []byte) (int, error) {
	r.n++
	if r.n == 1 {
		r.cancel()
	}
	if r.n > 1000 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// ---------------------------------------------------------------- pruebas

func testEmptyList(t *testing.T, s store.Store) {
	if n := len(list(t, s, nil)); n != 0 {
		t.Errorf("un almacén nuevo debería estar vacío, tiene %d entradas", n)
	}
}

func testEnsureRootIdempotent(t *testing.T, s store.Store) {
	if err := s.EnsureRoot(bg); err != nil {
		t.Errorf("segunda llamada a EnsureRoot: %v", err)
	}
}

func testMkdirNested(t *testing.T, s store.Store) {
	if err := s.Mkdir(bg, "a/b/c"); err != nil {
		t.Fatal(err)
	}
	if err := s.Mkdir(bg, "a/b/c"); err != nil {
		t.Errorf("Mkdir debería ser idempotente: %v", err)
	}
	got := list(t, s, nil)
	for _, want := range []string{"a", "a/b", "a/b/c"} {
		e, ok := got[want]
		if !ok {
			t.Errorf("falta la carpeta %q", want)
			continue
		}
		if !e.IsDir {
			t.Errorf("%q debería ser una carpeta", want)
		}
	}
}

func testPutOpenRoundTrip(t *testing.T, s store.Store) {
	mt := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	meta := store.Entry{Size: 5, ModTime: mt, Mode: 0o644}

	// Put crea las carpetas que falten ("docs").
	got, err := s.Put(bg, "docs/a.txt", strings.NewReader("hola!"), meta)
	if err != nil {
		t.Fatal(err)
	}
	if got.Size != 5 || got.IsDir {
		t.Errorf("Put devolvió %+v", got)
	}
	if s.Capabilities().PreservesModTime {
		if d := got.ModTime.Sub(mt); d < -2*time.Second || d > 2*time.Second {
			t.Errorf("la fecha debería conservarse: es %v, quería %v", got.ModTime, mt)
		}
	}

	rc, e, err := s.Open(bg, "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "hola!" || e.Size != 5 {
		t.Errorf("Open dio %q con tamaño %d", data, e.Size)
	}

	l := list(t, s, nil)
	if d, ok := l["docs"]; !ok || !d.IsDir {
		t.Errorf("debería existir la carpeta docs: %+v", d)
	}
	if f, ok := l["docs/a.txt"]; !ok || f.IsDir || f.Size != 5 {
		t.Errorf("docs/a.txt en el listado: %+v", f)
	}
}

func testPutOverwrite(t *testing.T, s store.Store) {
	put(t, s, "x.txt", "contenido largo")
	put(t, s, "x.txt", "corto")
	if got := read(t, s, "x.txt"); got != "corto" {
		t.Errorf("contenido = %q, quería %q", got, "corto")
	}
	if n := len(list(t, s, nil)); n != 1 {
		t.Errorf("debería haber 1 entrada (sin temporales ni restos), hay %d", n)
	}
}

func testDelete(t *testing.T, s store.Store) {
	put(t, s, "f.txt", "x")
	if err := s.Delete(bg, "f.txt"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Open(bg, "f.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("tras borrar, Open debería dar fs.ErrNotExist, dio %v", err)
	}
	if err := s.Delete(bg, "f.txt"); err != nil {
		t.Errorf("borrar algo que no existe no debería ser un error: %v", err)
	}

	if err := s.Mkdir(bg, "d"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(bg, "d"); err != nil {
		t.Errorf("borrar una carpeta vacía: %v", err)
	}
	if n := len(list(t, s, nil)); n != 0 {
		t.Errorf("debería quedar vacío, tiene %d entradas", n)
	}
}

func testOpenMissing(t *testing.T, s store.Store) {
	for _, p := range []string{"no-existe.txt", "carpeta/no-existe.txt"} {
		rc, _, err := s.Open(bg, p)
		if rc != nil {
			rc.Close()
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Open(%q): err = %v, quería fs.ErrNotExist", p, err)
		}
	}
}

func testInvalidPaths(t *testing.T, s store.Store) {
	for _, p := range []string{"", ".", "..", "../x", "/abs", "a/../b", "a//b", "a/"} {
		if _, err := s.Put(bg, p, strings.NewReader("x"), store.Entry{Size: 1}); err == nil {
			t.Errorf("Put(%q) debería fallar", p)
		}
		if rc, _, err := s.Open(bg, p); err == nil {
			rc.Close()
			t.Errorf("Open(%q) debería fallar", p)
		}
		if err := s.Mkdir(bg, p); err == nil {
			t.Errorf("Mkdir(%q) debería fallar", p)
		}
		if err := s.Delete(bg, p); err == nil {
			t.Errorf("Delete(%q) debería fallar", p)
		}
	}
	if n := len(list(t, s, nil)); n != 0 {
		t.Errorf("las rutas no válidas dejaron %d entradas", n)
	}
}

func testListIgnore(t *testing.T, s store.Store) {
	put(t, s, "keep.txt", "1")
	put(t, s, "skip.log", "2")
	put(t, s, "skipdir/x.txt", "3")
	put(t, s, "keepdir/y.txt", "4")

	ignore := func(rel string, isDir bool) bool {
		return strings.HasSuffix(rel, ".log") || (isDir && rel == "skipdir")
	}
	got := list(t, s, ignore)

	for _, want := range []string{"keep.txt", "keepdir", "keepdir/y.txt"} {
		if _, ok := got[want]; !ok {
			t.Errorf("falta %q en el listado", want)
		}
	}
	if len(got) != 3 {
		t.Errorf("hay %d entradas, quería 3: %v", len(got), got)
	}
}

func testSpecialNames(t *testing.T, s store.Store) {
	const name = "ñandú & café #1 100%.txt"
	put(t, s, name, "raro")
	if got := read(t, s, name); got != "raro" {
		t.Errorf("contenido = %q", got)
	}
	if _, ok := list(t, s, nil)[name]; !ok {
		t.Errorf("%q no aparece en el listado con ese nombre exacto", name)
	}
}

func testCanceledContext(t *testing.T, s store.Store) {
	// Ya cancelado antes de empezar.
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := s.Put(ctx, "x.txt", strings.NewReader("x"), store.Entry{Size: 1}); err == nil {
		t.Error("Put con el contexto cancelado debería fallar")
	}

	// Cancelado a mitad de la copia: no debe quedar nada a medias.
	ctx2, cancel2 := context.WithCancel(bg)
	defer cancel2()
	if _, err := s.Put(ctx2, "y.txt", &cancelingReader{cancel: cancel2}, store.Entry{Size: 1 << 20}); err == nil {
		t.Error("Put cancelado a mitad debería fallar")
	}
	if n := len(list(t, s, nil)); n != 0 {
		t.Errorf("tras cancelar no debería haber entradas, hay %d", n)
	}
}

func testStat(t *testing.T, s store.Store) {
	put(t, s, "d/a.txt", "hola")

	e, err := s.Stat(bg, "d/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if e.IsDir || e.Size != 4 {
		t.Errorf("Stat de un archivo: %+v", e)
	}
	if e, err := s.Stat(bg, "d"); err != nil || !e.IsDir {
		t.Errorf("Stat de una carpeta: %+v, %v", e, err)
	}
	if _, err := s.Stat(bg, "nada"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat de algo inexistente: err = %v, quería fs.ErrNotExist", err)
	}
	if _, err := s.Stat(bg, "../x"); err == nil {
		t.Error("Stat de una ruta no válida debería fallar")
	}
}

func testMove(t *testing.T, s store.Store) {
	put(t, s, "a.txt", "uno")
	if err := s.Move(bg, "a.txt", "sub/dir/b.txt"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s, "sub/dir/b.txt"); got != "uno" {
		t.Errorf("contenido tras mover = %q", got)
	}
	if _, err := s.Stat(bg, "a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("el origen debería haber desaparecido, err = %v", err)
	}

	// Sustituye un archivo que ya existe.
	put(t, s, "c.txt", "nuevo")
	if err := s.Move(bg, "c.txt", "sub/dir/b.txt"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s, "sub/dir/b.txt"); got != "nuevo" {
		t.Errorf("tras sustituir = %q, quería %q", got, "nuevo")
	}

	// Un origen inexistente falla sin dejar carpetas por el camino.
	err := s.Move(bg, "no-existe.txt", "carpeta-nueva/x.txt")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("origen inexistente: err = %v, quería fs.ErrNotExist", err)
	}
	if _, ok := list(t, s, nil)["carpeta-nueva"]; ok {
		t.Error("un Move fallido no debe dejar carpetas creadas")
	}

	// Mover un archivo sobre una carpeta da error.
	if err := s.Mkdir(bg, "dd"); err != nil {
		t.Fatal(err)
	}
	put(t, s, "e.txt", "x")
	if err := s.Move(bg, "e.txt", "dd"); err == nil {
		t.Error("mover un archivo sobre una carpeta debería fallar")
	}

	// Rutas no válidas.
	if err := s.Move(bg, "../x", "y.txt"); err == nil {
		t.Error("origen no válido debería fallar")
	}
	if err := s.Move(bg, "e.txt", "/abs"); err == nil {
		t.Error("destino no válido debería fallar")
	}
}

func testListDir(t *testing.T, s store.Store) {
	put(t, s, "p/q/a.txt", "1")
	put(t, s, "p/b.txt", "2")
	put(t, s, "otro.txt", "3")

	got, err := s.ListDir(bg, "p")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"q", "q/a.txt", "b.txt"} {
		if _, ok := got[want]; !ok {
			t.Errorf("falta %q en el listado de p: %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("hay %d entradas, quería 3: %v", len(got), got)
	}

	if _, err := s.ListDir(bg, "no-existe"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ListDir de algo inexistente: err = %v", err)
	}
	if _, err := s.ListDir(bg, "../x"); err == nil {
		t.Error("ListDir de una ruta no válida debería fallar")
	}
}

func testReservedDirHidden(t *testing.T, s store.Store) {
	put(t, s, ".syncer/papelera/x.txt", "dentro")
	put(t, s, "visible.txt", "fuera")

	got := list(t, s, nil)
	for k := range got {
		if k == ".syncer" || strings.HasPrefix(k, ".syncer/") {
			t.Errorf("List no debería incluir %q", k)
		}
	}
	if _, ok := got["visible.txt"]; !ok || len(got) != 1 {
		t.Errorf("List debería tener solo visible.txt: %v", got)
	}

	sub, err := s.ListDir(bg, ".syncer")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sub["papelera/x.txt"]; !ok {
		t.Errorf("ListDir(.syncer) debería ver papelera/x.txt: %v", sub)
	}
}
