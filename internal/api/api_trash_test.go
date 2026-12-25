package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"syncer/internal/config"
	"syncer/internal/manager"
	"syncer/internal/store"
	"syncer/internal/trash"
)

// newTrashAPI crea un servidor con un par "p" en pausa (para que el motor no
// interfiera) y devuelve sus carpetas de origen y destino.
func newTrashAPI(t *testing.T) (ts *httptest.Server, src, dst string) {
	t.Helper()
	base := t.TempDir()
	src = filepath.Join(base, "src")
	dst = filepath.Join(base, "dst")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.Pairs = []config.Pair{{Name: "p", Source: src, Destination: dst, Paused: true}}
	path := filepath.Join(base, "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := manager.New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m, token: testToken}
	ts = httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, src, dst
}

func leaveInTrash(t *testing.T, dst, p, content string) {
	t.Helper()
	s := store.NewLocal(dst)
	ctx := context.Background()
	if _, err := s.Put(ctx, p, strings.NewReader(content), store.Entry{Size: int64(len(content)), ModTime: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := trash.Move(ctx, s, trash.KindDeleted, p, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func listTrash(t *testing.T, ts *httptest.Server, pair string) []trash.Item {
	t.Helper()
	code, body := do(t, ts, "GET", "/api/trash?pair="+pair, testToken, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /api/trash: %d %s", code, body)
	}
	var resp struct {
		Items []trash.Item `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Items
}

func TestTrashListRestoreAndEmpty(t *testing.T) {
	ts, src, dst := newTrashAPI(t)
	leaveInTrash(t, dst, "docs/a.txt", "hola")

	items := listTrash(t, ts, "p")
	if len(items) != 1 || items[0].Path != "docs/a.txt" {
		t.Fatalf("papelera inesperada: %+v", items)
	}

	// Restaurar: el archivo vuelve a la carpeta de ORIGEN.
	code, body := do(t, ts, "POST", "/api/trash/restore", testToken, map[string]string{"pair": "p", "id": items[0].ID})
	if code != http.StatusOK || !strings.Contains(string(body), "docs/a.txt") {
		t.Fatalf("restore: %d %s", code, body)
	}
	got, err := os.ReadFile(filepath.Join(src, "docs", "a.txt"))
	if err != nil || string(got) != "hola" {
		t.Errorf("archivo restaurado en el origen = %q, %v", got, err)
	}
	if left := listTrash(t, ts, "p"); len(left) != 0 {
		t.Errorf("tras restaurar, la papelera debería estar vacía: %+v", left)
	}

	// Restaurar algo que ya no está da error.
	if code, _ := do(t, ts, "POST", "/api/trash/restore", testToken, map[string]string{"pair": "p", "id": items[0].ID}); code != http.StatusBadRequest {
		t.Errorf("restaurar dos veces: código %d, quería 400", code)
	}

	// Vaciar.
	leaveInTrash(t, dst, "b.txt", "x")
	leaveInTrash(t, dst, "c.txt", "y")
	code, body = do(t, ts, "POST", "/api/trash/empty", testToken, map[string]string{"pair": "p"})
	if code != http.StatusOK || !strings.Contains(string(body), `"removed":2`) {
		t.Fatalf("empty: %d %s", code, body)
	}
	if left := listTrash(t, ts, "p"); len(left) != 0 {
		t.Errorf("tras vaciar: %+v", left)
	}
}

func TestTrashUnknownPairAndAuth(t *testing.T) {
	ts, _, _ := newTrashAPI(t)

	if code, _ := do(t, ts, "GET", "/api/trash?pair=nada", testToken, nil); code != http.StatusBadRequest {
		t.Errorf("par inexistente: código %d, quería 400", code)
	}
	if code, _ := do(t, ts, "GET", "/api/trash?pair=p", "", nil); code != http.StatusUnauthorized {
		t.Errorf("sin token: código %d, quería 401", code)
	}
	if code, _ := do(t, ts, "POST", "/api/trash/restore", testToken, `{"pair":"p","id":"x","raro":1}`); code != http.StatusBadRequest {
		t.Errorf("campo desconocido: código %d, quería 400", code)
	}
}

func TestTrashSidesInTwoWayPairs(t *testing.T) {
	base := t.TempDir()
	src, dst := filepath.Join(base, "src"), filepath.Join(base, "dst")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Pairs = []config.Pair{{Name: "p", Source: src, Destination: dst, Mode: config.ModeTwoWay, Paused: true}}
	path := filepath.Join(base, "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := manager.New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{m: m, token: testToken}).Handler())
	t.Cleanup(ts.Close)

	leaveInTrash(t, src, "a.txt", "en el origen")
	leaveInTrash(t, dst, "b.txt", "en el destino")

	list := func(side string) []trash.Item {
		code, body := do(t, ts, "GET", "/api/trash?pair=p&side="+side, testToken, nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/trash (%q): %d %s", side, code, body)
		}
		var resp struct {
			Items []trash.Item `json:"items"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Items
	}

	if items := list(""); len(items) != 1 || items[0].Path != "b.txt" {
		t.Errorf("por defecto debería verse la papelera del destino: %+v", items)
	}
	srcItems := list("src")
	if len(srcItems) != 1 || srcItems[0].Path != "a.txt" {
		t.Fatalf("la papelera del origen: %+v", srcItems)
	}

	// En bidireccional se restaura en la misma carpeta de la que salió.
	code, body := do(t, ts, "POST", "/api/trash/restore", testToken, map[string]string{"pair": "p", "side": "src", "id": srcItems[0].ID})
	if code != http.StatusOK {
		t.Fatalf("restore: %d %s", code, body)
	}
	if got, err := os.ReadFile(filepath.Join(src, "a.txt")); err != nil || string(got) != "en el origen" {
		t.Errorf("a.txt debería volver al origen: %q, %v", got, err)
	}
	if items := list("src"); len(items) != 0 {
		t.Errorf("la papelera del origen debería quedar vacía: %+v", items)
	}

	if code, _ := do(t, ts, "GET", "/api/trash?pair=p&side=raro", testToken, nil); code != http.StatusBadRequest {
		t.Errorf("lado desconocido: código %d, quería 400", code)
	}
}
