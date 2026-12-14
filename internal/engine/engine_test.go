package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"syncer/internal/config"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("tiempo agotado esperando: %s", what)
}

func noLog(string, ...any) {}

func TestSyncOnceRespectsIgnore(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	write(t, src, "a.txt", "contenido")
	write(t, src, "~$a.docx", "bloqueo de Word")
	write(t, src, "node_modules/x.js", "js")
	write(t, dst, "Thumbs.db", "basura ignorada")
	write(t, dst, "extra.txt", "sobra")

	job, err := NewJob(
		config.Pair{Name: "t", Source: src, Destination: dst, Delete: true},
		[]string{"~$*", "node_modules/", "Thumbs.db"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := job.SyncOnce(context.Background(), false, noLog); err != nil {
		t.Fatal(err)
	}

	if !exists(dst, "a.txt") {
		t.Error("a.txt debería haberse copiado")
	}
	if exists(dst, "~$a.docx") {
		t.Error("el fichero de bloqueo no debería copiarse")
	}
	if exists(dst, "node_modules") {
		t.Error("node_modules no debería copiarse")
	}
	if !exists(dst, "Thumbs.db") {
		t.Error("un fichero ignorado en el destino no debe borrarse, aunque delete esté activo")
	}
	if exists(dst, "extra.txt") {
		t.Error("extra.txt debería haberse borrado (delete activo)")
	}
}

func TestSyncOnceFailsWithoutTouchingDestinationWhenSourceIsMissing(t *testing.T) {
	base := t.TempDir()
	dst := filepath.Join(base, "dst")
	write(t, dst, "importante.txt", "no debe borrarse")

	job, err := NewJob(
		config.Pair{Name: "t", Source: filepath.Join(base, "no-existe"), Destination: dst, Delete: true},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := job.SyncOnce(context.Background(), false, noLog); err == nil {
		t.Error("un origen inexistente debería dar error")
	}
	if !exists(dst, "importante.txt") {
		t.Error("el destino no debe tocarse si el origen no se puede leer")
	}
}

func TestRunAllSyncsEveryPair(t *testing.T) {
	src1, dst1 := t.TempDir(), t.TempDir()
	src2, dst2 := t.TempDir(), t.TempDir()
	write(t, src1, "uno.txt", "1")

	var jobs []Job
	for i, p := range []config.Pair{
		{Name: "p1", Source: src1, Destination: dst1},
		{Name: "p2", Source: src2, Destination: dst2},
	} {
		j, err := NewJob(p, nil)
		if err != nil {
			t.Fatalf("par %d: %v", i+1, err)
		}
		jobs = append(jobs, j)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- RunAll(ctx, jobs, 50*time.Millisecond, noLog) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("RunAll devolvió error: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("RunAll no terminó tras cancelar el contexto")
		}
	})

	// Sincronización inicial del primer par.
	eventually(t, "copia inicial en p1", func() bool { return exists(dst1, "uno.txt") })

	// Cambio en caliente en el segundo par.
	write(t, src2, "dos.txt", "2")
	eventually(t, "copia en caliente en p2", func() bool { return exists(dst2, "dos.txt") })
}

func TestSyncOnceStopsWhenCanceled(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "contenido")

	job, err := NewJob(config.Pair{Name: "t", Source: src, Destination: dst}, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := job.SyncOnce(ctx, false, noLog); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, quería context.Canceled", err)
	}
	if exists(dst, "a.txt") {
		t.Error("con el contexto cancelado no debería copiarse nada")
	}
}
