package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDir(t *testing.T) {
	root := t.TempDir()

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "deep", "b.txt"), []byte("12"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Un temporal de filecopy.Safe no debe aparecer en el inventario.
	if err := os.WriteFile(filepath.Join(root, ".syncer-123.tmp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Dir(root)
	if err != nil {
		t.Fatal(err)
	}

	wantFiles := map[string]int64{"a.txt": 3, "sub/deep/b.txt": 2}
	wantDirs := []string{"sub", "sub/deep"}

	for p, size := range wantFiles {
		e, ok := got[p]
		if !ok {
			t.Errorf("falta %q en el inventario", p)
			continue
		}
		if e.IsDir || e.Size != size {
			t.Errorf("%q = %+v, quería archivo de %d bytes", p, e, size)
		}
	}
	for _, p := range wantDirs {
		e, ok := got[p]
		if !ok {
			t.Errorf("falta el directorio %q", p)
			continue
		}
		if !e.IsDir {
			t.Errorf("%q debería ser directorio", p)
		}
	}
	if _, ok := got[".syncer-123.tmp"]; ok {
		t.Error("el fichero temporal no debería aparecer")
	}
	if len(got) != 4 {
		t.Errorf("hay %d entradas, quería 4: %v", len(got), got)
	}
}

func TestDirErrors(t *testing.T) {
	dir := t.TempDir()

	if _, err := Dir(filepath.Join(dir, "no-existe")); err == nil {
		t.Error("un directorio inexistente debería dar error")
	}

	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(file); err == nil {
		t.Error("una ruta que es un archivo debería dar error")
	}
}
