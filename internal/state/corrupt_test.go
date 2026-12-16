package state

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Daños en el interior del fichero (no solo en la cabecera) también se detectan.
func TestOpenDetectsDamagedPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs []Record
	for _, p := range []string{"a", "b", "c", "d", "e"} {
		recs = append(recs, rec(p))
	}
	if err := db.PutBase(bg, "p", recs); err != nil {
		t.Fatal(err)
	}
	// Pasar todo al fichero principal antes de estropearlo (en modo WAL, lo
	// reciente vive primero en el fichero -wal).
	if err := pragma(bg, db.sql, "wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	os.Remove(path + "-wal")
	os.Remove(path + "-shm")

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 3*4096 {
		t.Skipf("el fichero tiene %d bytes; la prueba supone páginas de 4096", info.Size())
	}

	// Estropear el inicio de la página 2 (la raíz de la primera tabla).
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xFF}, 64), 4096); err != nil {
		t.Fatal(err)
	}
	f.Close()

	if _, err := Open(path); err == nil {
		t.Fatal("Open debería detectar la página dañada")
	}

	db2, aside, err := OpenOrRecover(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if aside == "" {
		t.Error("el fichero dañado debería haberse apartado")
	}
	if got, err := db2.ListBase(bg, "p"); err != nil || len(got) != 0 {
		t.Errorf("la base nueva debería estar vacía: %v, %v", got, err)
	}
}
