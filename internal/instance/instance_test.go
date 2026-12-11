package instance

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestAcquireIsExclusive(t *testing.T) {
	// Aislamos el fichero de bloqueo (Linux/macOS) para no dejar basura.
	tmp := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", tmp)
	t.Setenv("HOME", tmp)

	name := fmt.Sprintf("test-%d-%d", os.Getpid(), time.Now().UnixNano())

	release, err := Acquire(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(name); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("segunda adquisición: err = %v, quería ErrAlreadyRunning", err)
	}
	release()

	release2, err := Acquire(name)
	if err != nil {
		t.Fatalf("tras liberar debería poder adquirirse de nuevo: %v", err)
	}
	release2()
}
