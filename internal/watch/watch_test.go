package watch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testDebounce = 50 * time.Millisecond

func waitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no se detectó el cambio a tiempo")
	}
}

// settle espera a que se calmen los eventos pendientes y vacía el canal.
func settle(ch <-chan struct{}) {
	time.Sleep(6 * testDebounce)
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// startWatcher lanza Run y espera a su sincronización inicial, que garantiza
// que la vigilancia ya está activa.
func startWatcher(t *testing.T, root string) <-chan struct{} {
	t.Helper()
	signals := make(chan struct{}, 100)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		done <- Run(ctx, root, testDebounce, func() error {
			select {
			case signals <- struct{}{}:
			default:
			}
			return nil
		}, func(string, ...any) {})
	}()

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run devolvió error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Run no terminó tras cancelar el contexto")
		}
	})

	waitSignal(t, signals)
	settle(signals)
	return signals
}

func TestRunDetectsNewFile(t *testing.T) {
	root := t.TempDir()
	signals := startWatcher(t, root)

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, signals)
}

func TestRunWatchesNewSubdirectories(t *testing.T) {
	root := t.TempDir()
	signals := startWatcher(t, root)

	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, signals)
	settle(signals)

	if err := os.WriteFile(filepath.Join(sub, "b.txt"), []byte("dentro"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, signals)
}

// Modificar el contenido de un archivo que ya existía en una subcarpeta (sin
// crear ni borrar nada) también debe detectarse.
func TestRunDetectsEditsInsideExistingSubdirectories(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "sub", "deep", "c.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("uno"), 0o644); err != nil {
		t.Fatal(err)
	}
	signals := startWatcher(t, root)

	if err := os.WriteFile(file, []byte("uno y más"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, signals)
}

// Reproduce lo que hace el Explorador al borrar una carpeta: la mueve fuera
// (a la Papelera). Si la vigilancia dejara manejadores abiertos en las
// subcarpetas, Windows lo rechazaría.
func TestRunAllowsMovingWatchedSubdirectoriesOut(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	signals := startWatcher(t, root)

	if err := os.Rename(filepath.Join(root, "a"), filepath.Join(outside, "a")); err != nil {
		t.Fatalf("no se pudo mover una carpeta vigilada: %v", err)
	}
	waitSignal(t, signals)
}
