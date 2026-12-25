// Package api sirve la interfaz web local de syncer: una página y una pequeña
// API JSON, solo accesibles desde este equipo y protegidas con un token que
// cambia en cada arranque.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"syncer/internal/config"
	"syncer/internal/engine"
	"syncer/internal/manager"
)

//go:embed web/index.html
var indexHTML []byte

// Server es el servidor de la interfaz local.
type Server struct {
	m     *manager.Manager
	token string
	ln    net.Listener
	srv   *http.Server
}

// New abre un puerto libre en 127.0.0.1 y empieza a servir.
func New(m *manager.Manager, logf engine.Logf) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		ln.Close()
		return nil, err
	}

	s := &Server{m: m, token: hex.EncodeToString(raw), ln: ln}
	s.srv = &http.Server{
		Handler:           s.hostCheck(s.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("ERROR del servidor de la interfaz: %v", err)
		}
	}()
	return s, nil
}

// URL es la dirección para abrir la interfaz. Lleva el token tras el "#", que
// el navegador nunca envía al servidor: lo lee la propia página.
func (s *Server) URL() string {
	return "http://" + s.ln.Addr().String() + "/#" + s.token
}

// Close detiene el servidor.
func (s *Server) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.srv.Shutdown(ctx)
}

// hostCheck rechaza peticiones cuyo Host no sea el nuestro (protege contra
// ataques de "DNS rebinding" desde páginas web).
func (s *Server) hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != s.ln.Addr().String() {
			http.Error(w, "host no permitido", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Handler devuelve las rutas del servidor.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /api/status", s.auth(s.status))
	mux.HandleFunc("GET /api/config", s.auth(s.getConfig))
	mux.HandleFunc("PUT /api/config", s.auth(s.putConfig))
	mux.HandleFunc("POST /api/pause", s.auth(s.pause))
	mux.HandleFunc("POST /api/resume", s.auth(s.resume))
	mux.HandleFunc("GET /api/trash", s.auth(s.trashList))
	mux.HandleFunc("POST /api/trash/restore", s.auth(s.trashRestore))
	mux.HandleFunc("POST /api/trash/empty", s.auth(s.trashEmpty))
	mux.HandleFunc("GET /api/conflicts", s.auth(s.conflictList))
	mux.HandleFunc("POST /api/conflicts/resolve", s.auth(s.conflictResolve))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Syncer-Token")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "no autorizado: abre esta página desde el icono de Syncer")
			return
		}
		next(w, r)
	}
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy",
		"default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'")
	w.Write(indexHTML)
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.m.Status())
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.m.Config())
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	var cfg config.Config
	if err := dec.Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "JSON no válido: "+err.Error())
		return
	}
	if err := cfg.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.m.Apply(cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.m.Config())
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	s.m.Pause()
	writeJSON(w, http.StatusOK, s.m.Status())
}

func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	if err := s.m.Resume(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.m.Status())
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// ---------------------------------------------------------------- papelera

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "JSON no válido: "+err.Error())
		return false
	}
	return true
}

func (s *Server) trashList(w http.ResponseWriter, r *http.Request) {
	items, err := s.m.TrashList(r.Context(), r.URL.Query().Get("pair"), r.URL.Query().Get("side"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) trashRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pair string `json:"pair"`
		Side string `json:"side"`
		ID   string `json:"id"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	restored, err := s.m.TrashRestore(r.Context(), req.Pair, req.Side, req.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"restored_as": restored})
}

func (s *Server) trashEmpty(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pair string `json:"pair"`
		Side string `json:"side"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	n, err := s.m.TrashEmpty(r.Context(), req.Pair, req.Side)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"removed": n})
}

// ---------------------------------------------------------------- conflictos

func (s *Server) conflictList(w http.ResponseWriter, r *http.Request) {
	items, err := s.m.Conflicts(r.Context(), r.URL.Query().Get("pair"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) conflictResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Pair   string `json:"pair"`
		Path   string `json:"path"`
		Choice string `json:"choice"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.m.ResolveConflict(r.Context(), req.Pair, req.Path, req.Choice); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
