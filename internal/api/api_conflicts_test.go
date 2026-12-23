package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"syncer/internal/config"
	"syncer/internal/manager"
	"syncer/internal/state"
)

func TestConflictEndpoints(t *testing.T) {
	base := t.TempDir()
	src, dst := filepath.Join(base, "src"), filepath.Join(base, "dst")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for _, f := range []struct{ dir, content string }{{src, "version del origen"}, {dst, "version del destino"}} {
		p := filepath.Join(f.dir, "f.txt")
		if err := os.WriteFile(p, []byte(f.content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.Pairs = []config.Pair{{Name: "p", Source: src, Destination: dst, Mode: config.ModeTwoWay, Conflict: config.ConflictAsk, Paused: true}}
	cfgPath := filepath.Join(base, "config.json")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(base, "state.db")
	m, err := manager.New(cfgPath, noLog, manager.WithStatePath(statePath))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	id := m.Config().Pairs[0].ID

	// Un conflicto detectado antes (lo escribe el motor; aquí lo simulamos).
	db, err := state.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	err = db.SetConflicts(context.Background(), id, []state.Conflict{
		{Path: "f.txt", Kind: state.ConflictContent, Reason: "los dos lados han cambiado", AInfo: "18 B", BInfo: "19 B"},
		{Path: "raro", Kind: state.ConflictType, Reason: "archivo y carpeta"},
	})
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m, token: testToken}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	list := func() []manager.ConflictInfo {
		code, body := do(t, ts, "GET", "/api/conflicts?pair=p", testToken, nil)
		if code != http.StatusOK {
			t.Fatalf("GET /api/conflicts: %d %s", code, body)
		}
		var resp struct {
			Items []manager.ConflictInfo `json:"items"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Items
	}

	items := list()
	if len(items) != 2 || items[0].Path != "f.txt" || !items[0].Resolvable || items[1].Path != "raro" || items[1].Resolvable {
		t.Fatalf("conflictos inesperados: %+v", items)
	}

	// Opciones no válidas.
	if code, _ := do(t, ts, "POST", "/api/conflicts/resolve", testToken, map[string]string{"pair": "p", "path": "f.txt", "choice": "raro"}); code != http.StatusBadRequest {
		t.Errorf("opción desconocida: código %d, quería 400", code)
	}
	if code, _ := do(t, ts, "GET", "/api/conflicts?pair=nada", testToken, nil); code != http.StatusBadRequest {
		t.Errorf("par inexistente: código %d, quería 400", code)
	}
	if code, _ := do(t, ts, "GET", "/api/conflicts?pair=p", "", nil); code != http.StatusUnauthorized {
		t.Errorf("sin token: código %d, quería 401", code)
	}

	// Resolver quedándose con el origen.
	code, body := do(t, ts, "POST", "/api/conflicts/resolve", testToken, map[string]string{"pair": "p", "path": "f.txt", "choice": "a"})
	if code != http.StatusOK {
		t.Fatalf("resolver: %d %s", code, body)
	}
	got, err := os.ReadFile(filepath.Join(dst, "f.txt"))
	if err != nil || string(got) != "version del origen" {
		t.Errorf("el destino debería tener la versión del origen: %q, %v", got, err)
	}
	items = list()
	if len(items) != 1 || items[0].Path != "raro" {
		t.Errorf("solo debería quedar el conflicto de tipo: %+v", items)
	}
}
