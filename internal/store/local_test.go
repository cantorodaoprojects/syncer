package store_test

import (
	"path/filepath"
	"testing"

	"syncer/internal/store"
	"syncer/internal/store/storetest"
)

func TestLocalSatisfiesStoreContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		// La raíz todavía no existe: EnsureRoot debe crearla.
		return store.NewLocal(filepath.Join(t.TempDir(), "raiz"))
	})
}

func TestLocalCapabilities(t *testing.T) {
	c := store.NewLocal("x").Capabilities()
	if !c.PreservesModTime || !c.AtomicPut {
		t.Errorf("capacidades = %+v, quería fecha conservada y escritura atómica", c)
	}
}
