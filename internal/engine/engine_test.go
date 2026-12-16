package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"syncer/internal/config"
	"syncer/internal/store"
	"syncer/internal/trash"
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

func TestSyncOnceMovesDeletedFilesToTrashAndStaysIdle(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "uno")
	write(t, dst, "extra.txt", "sobra")

	job, err := NewJob(config.Pair{Name: "t", Source: src, Destination: dst, Delete: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	job = job.WithTrash(trash.Policy{})

	if _, err := job.SyncOnce(context.Background(), false, noLog); err != nil {
		t.Fatal(err)
	}
	if exists(dst, "extra.txt") {
		t.Error("extra.txt debería haberse movido a la papelera")
	}
	items, err := trash.List(context.Background(), store.NewLocal(dst))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Path != "extra.txt" || items[0].Kind != trash.KindDeleted {
		t.Fatalf("papelera inesperada: %+v", items)
	}

	// La papelera no cuenta como contenido: una segunda pasada no hace nada.
	n, err := job.SyncOnce(context.Background(), false, noLog)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("la segunda sincronización debería estar vacía, planificó %d acciones", n)
	}
}

func TestSyncOnceKeepsPreviousVersionInTrash(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	write(t, src, "a.txt", "contenido nuevo y más largo")
	write(t, dst, "a.txt", "viejo")

	job, err := NewJob(config.Pair{Name: "t", Source: src, Destination: dst}, nil)
	if err != nil {
		t.Fatal(err)
	}
	job = job.WithTrash(trash.Policy{})
	if _, err := job.SyncOnce(context.Background(), false, noLog); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "a.txt"))
	if err != nil || string(got) != "contenido nuevo y más largo" {
		t.Fatalf("a.txt = %q, %v", got, err)
	}
	items, err := trash.List(context.Background(), store.NewLocal(dst))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != trash.KindVersions {
		t.Fatalf("papelera inesperada: %+v", items)
	}
	old, err := os.ReadFile(filepath.Join(dst, ".syncer", filepath.FromSlash(items[0].ID)))
	if err != nil || string(old) != "viejo" {
		t.Errorf("la versión anterior = %q, %v", old, err)
	}
}

func TestJobsFromConfigUsesTrashSettings(t *testing.T) {
	base := t.TempDir()
	pair := config.Pair{Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d")}

	cfg := config.Default()
	cfg.Pairs = []config.Pair{pair}
	jobs, err := JobsFromConfig(cfg)
	if err != nil || len(jobs) != 1 || !jobs[0].trashOn {
		t.Fatalf("por defecto la papelera debería estar activa: %v, %+v", err, jobs)
	}

	cfg.Trash = &config.TrashConfig{Enabled: false}
	jobs, err = JobsFromConfig(cfg)
	if err != nil || len(jobs) != 1 || jobs[0].trashOn {
		t.Fatalf("con la papelera desactivada no debería usarse: %v, %+v", err, jobs)
	}
}

func TestTrashPolicyFromConfig(t *testing.T) {
	p := TrashPolicy(config.TrashConfig{Enabled: true, RetentionDays: 2, MaxSizeMB: 3})
	if p.MaxAge != 48*time.Hour || p.MaxBytes != 3<<20 {
		t.Errorf("política = %+v", p)
	}
	if p := TrashPolicy(config.TrashConfig{}); p.MaxAge != 0 || p.MaxBytes != 0 {
		t.Errorf("con ceros no debería haber límites: %+v", p)
	}
}

func TestNewJobKeepsPairID(t *testing.T) {
	base := t.TempDir()
	job, err := NewJob(config.Pair{ID: "abc123", Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if job.ID != "abc123" {
		t.Errorf("job.ID = %q, quería abc123", job.ID)
	}
}
