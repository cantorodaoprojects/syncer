package logfile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestUTF8BOMOnlyOnNewFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	w, err := OpenUTF8BOM(path, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("primero ñ\n"))
	w.Close()

	// Al reabrir un fichero que ya existe, no se repite la marca.
	w, err = OpenUTF8BOM(path, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("segundo\n"))
	w.Close()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, utf8BOM) {
		t.Errorf("debería empezar por la marca UTF-8: %q", got)
	}
	if bytes.Count(got, utf8BOM) != 1 {
		t.Errorf("la marca debería aparecer una sola vez: %q", got)
	}
	if want := "primero ñ\nsegundo\n"; string(got[len(utf8BOM):]) != want {
		t.Errorf("contenido = %q, quería %q", got[len(utf8BOM):], want)
	}
}

func TestUTF8BOMAlsoAfterRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	w, err := OpenUTF8BOM(path, 60, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	line := []byte("0123456789012345678901234567890123456789\n") // 41 bytes
	for i := 0; i < 3; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}

	for _, p := range []string{path, path + ".1"} {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("leyendo %s: %v", p, err)
		}
		if !bytes.HasPrefix(b, utf8BOM) {
			t.Errorf("%s debería empezar por la marca UTF-8", p)
		}
	}
}

func TestPlainOpenWritesNoBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	w, err := Open(path, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("x\n"))
	w.Close()
	if got, _ := os.ReadFile(path); string(got) != "x\n" {
		t.Errorf("Open normal no debería añadir marca: %q", got)
	}
}
