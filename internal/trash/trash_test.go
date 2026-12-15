package trash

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

var bg = context.Background()

func put(t *testing.T, s store.Store, p, content string) {
	t.Helper()
	_, err := s.Put(bg, p, strings.NewReader(content), store.Entry{Size: int64(len(content)), ModTime: time.Now()})
	if err != nil {
		t.Fatalf("Put(%q): %v", p, err)
	}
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
		t.Fatal(err)
	}
	return string(b)
}

func list(t *testing.T, s store.Store) []Item {
	t.Helper()
	items, err := List(bg, s)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestMoveAndList(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	put(t, s, "docs/a.txt", "hola")
	now := time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)

	dest, err := Move(bg, s, KindDeleted, "docs/a.txt", now)
	if err != nil {
		t.Fatal(err)
	}
	if want := ".syncer/papelera/20261214-103000/docs/a.txt"; dest != want {
		t.Errorf("destino = %q, quería %q", dest, want)
	}
	if _, err := s.Stat(bg, "docs/a.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("el original debería haberse movido, err = %v", err)
	}

	items := list(t, s)
	if len(items) != 1 {
		t.Fatalf("hay %d entradas, quería 1: %+v", len(items), items)
	}
	it := items[0]
	if it.Path != "docs/a.txt" || it.Kind != KindDeleted || it.Size != 4 || !it.Deleted.Equal(now) ||
		it.ID != "papelera/20261214-103000/docs/a.txt" {
		t.Errorf("entrada inesperada: %+v", it)
	}

	// La papelera no aparece en el listado normal del almacén.
	l, err := s.List(bg, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k := range l {
		if strings.HasPrefix(k, ".syncer") {
			t.Errorf("List no debería incluir %q", k)
		}
	}
}

func TestMoveRejectsUnknownKind(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	put(t, s, "a.txt", "x")
	if _, err := Move(bg, s, "otra", "a.txt", time.Now()); err == nil {
		t.Error("un tipo desconocido debería rechazarse")
	}
}

func TestMoveSameSecondDoesNotOverwrite(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	now := time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)

	put(t, s, "a.txt", "uno")
	if _, err := Move(bg, s, KindDeleted, "a.txt", now); err != nil {
		t.Fatal(err)
	}
	put(t, s, "a.txt", "dos")
	if _, err := Move(bg, s, KindDeleted, "a.txt", now); err != nil {
		t.Fatal(err)
	}

	items := list(t, s)
	if len(items) != 2 {
		t.Fatalf("hay %d entradas, quería 2", len(items))
	}
	seen := map[string]bool{}
	for _, it := range items {
		seen[read(t, s, ".syncer/"+it.ID)] = true
	}
	if !seen["uno"] || !seen["dos"] {
		t.Errorf("deberían conservarse las dos versiones, hay %v", seen)
	}
}

func TestListIgnoresJunk(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	put(t, s, ".syncer/papelera/basura.txt", "x")
	put(t, s, ".syncer/papelera/no-es-fecha/a.txt", "x")
	put(t, s, ".syncer/versiones/20261214-103000-x/a.txt", "x")
	if items := list(t, s); len(items) != 0 {
		t.Errorf("no debería listar nada, lista %+v", items)
	}
}

func TestPurgeByAge(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	put(t, s, "viejo.txt", "x")
	if _, err := Move(bg, s, KindDeleted, "viejo.txt", base.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	put(t, s, "nuevo.txt", "x")
	if _, err := Move(bg, s, KindDeleted, "nuevo.txt", base.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	n, err := Purge(bg, s, Policy{MaxAge: 24 * time.Hour}, base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("se borraron %d, quería 1", n)
	}
	items := list(t, s)
	if len(items) != 1 || items[0].Path != "nuevo.txt" {
		t.Errorf("debería quedar solo nuevo.txt: %+v", items)
	}

	// Las carpetas de fecha vacías también se limpian.
	entries, err := s.ListDir(bg, ".syncer/papelera")
	if err != nil {
		t.Fatal(err)
	}
	for k := range entries {
		if strings.HasPrefix(k, "20261212-100000") {
			t.Errorf("la carpeta vacía %q debería haberse borrado", k)
		}
	}
}

func TestPurgeBySize(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	content := strings.Repeat("x", 100)

	for i, name := range []string{"a.txt", "b.txt", "c.txt"} {
		put(t, s, name, content)
		when := base.Add(-time.Duration(3-i) * time.Hour) // a la más antigua, c la más reciente
		if _, err := Move(bg, s, KindDeleted, name, when); err != nil {
			t.Fatal(err)
		}
	}

	n, err := Purge(bg, s, Policy{MaxBytes: 250}, base)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("se borraron %d, quería 1 (300 > 250 y 200 ≤ 250)", n)
	}
	items := list(t, s)
	if len(items) != 2 {
		t.Fatalf("deberían quedar 2: %+v", items)
	}
	for _, it := range items {
		if it.Path == "a.txt" {
			t.Error("a.txt era la más antigua y debería haberse borrado")
		}
	}
}

func TestClear(t *testing.T) {
	s := store.NewLocal(t.TempDir())
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for _, name := range []string{"a.txt", "b/c.txt", "d.txt"} {
		put(t, s, name, "x")
		if _, err := Move(bg, s, KindDeleted, name, now); err != nil {
			t.Fatal(err)
		}
	}
	n, err := Clear(bg, s)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("Clear devolvió %d, quería 3", n)
	}
	if items := list(t, s); len(items) != 0 {
		t.Errorf("debería estar vacía: %+v", items)
	}
}

func TestRestoreToOriginalOrSuffixed(t *testing.T) {
	trashSide := store.NewLocal(t.TempDir())
	target := store.NewLocal(t.TempDir())
	now := time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)

	put(t, trashSide, "docs/a.txt", "contenido")
	if _, err := Move(bg, trashSide, KindDeleted, "docs/a.txt", now); err != nil {
		t.Fatal(err)
	}
	got, err := Restore(bg, trashSide, target, list(t, trashSide)[0])
	if err != nil {
		t.Fatal(err)
	}
	if got != "docs/a.txt" {
		t.Errorf("restaurado en %q, quería docs/a.txt", got)
	}
	if read(t, target, got) != "contenido" {
		t.Error("el contenido restaurado no coincide")
	}
	if items := list(t, trashSide); len(items) != 0 {
		t.Errorf("tras restaurar, la papelera debería estar vacía: %+v", items)
	}

	// Si el original ya existe, se restaura con otro nombre y no se pisa nada.
	put(t, trashSide, "docs/a.txt", "otra versión")
	if _, err := Move(bg, trashSide, KindDeleted, "docs/a.txt", now); err != nil {
		t.Fatal(err)
	}
	got, err = Restore(bg, trashSide, target, list(t, trashSide)[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := "docs/a (restaurado 20261214-103000).txt"; got != want {
		t.Errorf("restaurado en %q, quería %q", got, want)
	}
	if read(t, target, "docs/a.txt") != "contenido" || read(t, target, got) != "otra versión" {
		t.Error("las dos versiones deberían conservarse")
	}
}

func TestRestoreVersionIsAlwaysSuffixed(t *testing.T) {
	trashSide := store.NewLocal(t.TempDir())
	target := store.NewLocal(t.TempDir())
	now := time.Date(2026, 12, 14, 10, 30, 0, 0, time.UTC)

	put(t, trashSide, "a.txt", "vieja")
	if _, err := Move(bg, trashSide, KindVersions, "a.txt", now); err != nil {
		t.Fatal(err)
	}
	got, err := Restore(bg, trashSide, target, list(t, trashSide)[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := "a (versión 20261214-103000).txt"; got != want {
		t.Errorf("restaurado en %q, quería %q", got, want)
	}
}

func TestSuffixName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"docs/a.txt", "docs/a (x).txt"},
		{"a", "a (x)"},
		{".env", ".env (x)"},
		{"a.tar.gz", "a.tar (x).gz"},
		{"x/y/z.md", "x/y/z (x).md"},
	}
	for _, c := range cases {
		if got := suffixName(c.in, "x"); got != c.want {
			t.Errorf("suffixName(%q) = %q, quería %q", c.in, got, c.want)
		}
	}
}

func TestParseStamp(t *testing.T) {
	good := []string{"20261214-103000", "20261214-103000-2", "20261214-103000-15"}
	bad := []string{"", "no-es-fecha", "20261214", "20261214-103000-", "20261214-103000-x", "20261214-103000x", "20261314-103000"}
	for _, s := range good {
		if _, ok := parseStamp(s); !ok {
			t.Errorf("parseStamp(%q) debería ser válido", s)
		}
	}
	for _, s := range bad {
		if _, ok := parseStamp(s); ok {
			t.Errorf("parseStamp(%q) debería ser inválido", s)
		}
	}
}
