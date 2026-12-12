package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"syncer/internal/config"
	"syncer/internal/manager"
)

const testToken = "token-de-prueba"

func noLog(string, ...any) {}

func newTestAPI(t *testing.T) (*httptest.Server, *manager.Manager) {
	t.Helper()
	cfg := config.Default()
	cfg.DebounceMs = 50
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	m, err := manager.New(path, noLog)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)

	s := &Server{m: m, token: testToken}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, m
}

func do(t *testing.T, ts *httptest.Server, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var rdr *bytes.Reader
	switch b := body.(type) {
	case nil:
		rdr = bytes.NewReader(nil)
	case string:
		rdr = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, ts.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Syncer-Token", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(res.Body)
	return res.StatusCode, buf.Bytes()
}

func TestIndexIsServedWithoutToken(t *testing.T) {
	ts, _ := newTestAPI(t)
	code, body := do(t, ts, "GET", "/", "", nil)
	if code != 200 || !strings.Contains(string(body), "<title>Syncer</title>") {
		t.Errorf("código %d, cuerpo inesperado", code)
	}
}

func TestAPIRequiresToken(t *testing.T) {
	ts, _ := newTestAPI(t)
	for _, tok := range []string{"", "otro-token"} {
		if code, _ := do(t, ts, "GET", "/api/status", tok, nil); code != http.StatusUnauthorized {
			t.Errorf("con token %q: código %d, quería 401", tok, code)
		}
	}
	if code, _ := do(t, ts, "GET", "/api/status", testToken, nil); code != 200 {
		t.Errorf("con token correcto: código %d, quería 200", code)
	}
}

func TestPutConfigValidAndInvalid(t *testing.T) {
	ts, m := newTestAPI(t)
	base := t.TempDir()

	code, body := do(t, ts, "GET", "/api/config", testToken, nil)
	if code != 200 {
		t.Fatalf("GET config: %d %s", code, body)
	}
	var cfg config.Config
	if err := json.Unmarshal(body, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Version != config.CurrentVersion {
		t.Errorf("versión = %d", cfg.Version)
	}

	cfg.Pairs = []config.Pair{{Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d")}}
	if code, body := do(t, ts, "PUT", "/api/config", testToken, cfg); code != 200 {
		t.Fatalf("PUT válido: %d %s", code, body)
	}
	if n := len(m.Config().Pairs); n != 1 {
		t.Errorf("el manager debería tener 1 par, tiene %d", n)
	}

	cfg.Pairs[0].Source = "relativa"
	code, body = do(t, ts, "PUT", "/api/config", testToken, cfg)
	if code != http.StatusBadRequest || !strings.Contains(string(body), "absoluta") {
		t.Errorf("PUT no válido: %d %s", code, body)
	}

	code, _ = do(t, ts, "PUT", "/api/config", testToken, `{"version":1,"campo_raro":true}`)
	if code != http.StatusBadRequest {
		t.Errorf("campo desconocido: código %d, quería 400", code)
	}
}

func TestPauseAndResume(t *testing.T) {
	ts, _ := newTestAPI(t)

	var st manager.Status
	code, body := do(t, ts, "POST", "/api/pause", testToken, nil)
	if code != 200 || json.Unmarshal(body, &st) != nil || !st.Paused {
		t.Fatalf("pause: %d %s", code, body)
	}
	code, body = do(t, ts, "POST", "/api/resume", testToken, nil)
	if code != 200 || json.Unmarshal(body, &st) != nil || st.Paused {
		t.Fatalf("resume: %d %s", code, body)
	}
}
