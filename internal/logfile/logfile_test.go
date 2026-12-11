package logfile

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("leyendo %s: %v", path, err)
	}
	return string(b)
}

func TestRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "app.log") // Open debe crear la carpeta
	w, err := Open(path, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	// Cada línea ocupa exactamente 50 bytes: caben dos por fichero.
	for i := 0; i < 10; i++ {
		line := fmt.Sprintf("%02d %s\n", i, strings.Repeat("x", 46))
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	main := readFile(t, path)
	if !strings.Contains(main, "08 ") || !strings.Contains(main, "09 ") {
		t.Errorf("el fichero actual debería tener las líneas 08 y 09, tiene: %q", main)
	}
	if got := readFile(t, path+".1"); !strings.Contains(got, "06 ") || !strings.Contains(got, "07 ") {
		t.Errorf("path.1 debería tener las líneas 06 y 07, tiene: %q", got)
	}
	if got := readFile(t, path+".2"); !strings.Contains(got, "04 ") || !strings.Contains(got, "05 ") {
		t.Errorf("path.2 debería tener las líneas 04 y 05, tiene: %q", got)
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Errorf("no debería existir path.3 (keep=2), err = %v", err)
	}
	for _, p := range []string{path, path + ".1", path + ".2"} {
		if info, err := os.Stat(p); err != nil || info.Size() > 100 {
			t.Errorf("%s: err=%v, tamaño debería ser <= 100", p, err)
		}
	}
}

func TestReopenAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	w, err := Open(path, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("primero\n"))
	w.Close()

	w, err = Open(path, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("segundo\n"))
	w.Close()

	if got := readFile(t, path); got != "primero\nsegundo\n" {
		t.Errorf("contenido = %q", got)
	}
}

func TestOpenRejectsBadParameters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	if _, err := Open(path, 0, 1); err == nil {
		t.Error("maxBytes = 0 debería rechazarse")
	}
	if _, err := Open(path, 100, 0); err == nil {
		t.Error("keep = 0 debería rechazarse")
	}
}

func TestNewLogfAddsTimestamp(t *testing.T) {
	var buf bytes.Buffer
	logf := NewLogf(&buf)
	logf("hola %d", 3)

	re := regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d hola 3\n$`)
	if !re.MatchString(buf.String()) {
		t.Errorf("formato inesperado: %q", buf.String())
	}
}
