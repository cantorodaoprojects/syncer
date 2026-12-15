package filecopy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestWriteAtomicCreatesDirsAndSetsModTime(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "a", "b", "f.txt")
	mt := time.Date(2023, 5, 6, 7, 8, 9, 0, time.UTC)

	if err := WriteAtomic(dst, strings.NewReader("hola"), mt, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hola" {
		t.Errorf("contenido = %q", got)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mt) {
		t.Errorf("modtime = %v, quería %v", info.ModTime(), mt)
	}
}

func TestWriteAtomicLeavesNothingWhenReaderFails(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "f.txt")
	boom := errors.New("boom")

	r := io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(boom))
	if err := WriteAtomic(dst, r, time.Time{}, 0); !errors.Is(err, boom) {
		t.Fatalf("err = %v, quería boom", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("no debería quedar nada (ni temporales), hay %d entradas", len(entries))
	}
}

func TestWriteAtomicKeepsOldContentWhenReaderFails(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(dst, []byte("viejo"), 0o644); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("nuevo a medias"), iotest.ErrReader(boom))
	if err := WriteAtomic(dst, r, time.Time{}, 0); err == nil {
		t.Fatal("debería fallar")
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "viejo" {
		t.Errorf("el contenido anterior debería conservarse, es %q", got)
	}
}
