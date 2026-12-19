// Package config define el fichero de configuración de syncer: qué pares
// origen -> destino se sincronizan y con qué opciones.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"syncer/internal/ignore"
	"syncer/internal/mirror"
)

const (
	CurrentVersion    = 1
	DefaultDebounceMs = 500
	minDebounceMs     = 50
	maxDebounceMs     = 60000
)

// DefaultIgnore son los patrones que se aplican por defecto: ficheros de
// bloqueo de Office, temporales y basura típica de los sistemas operativos.
var DefaultIgnore = []string{"~$*", "*.tmp", "Thumbs.db", "desktop.ini", ".DS_Store"}

// Config es el contenido completo del fichero de configuración.
type Config struct {
	Version    int      `json:"version"`
	DebounceMs int      `json:"debounce_ms"`
	Ignore     []string `json:"ignore"` // patrones globales, para todos los pares
	Trash      *TrashConfig `json:"trash,omitempty"` // papelera de sincronización; nil = valores por defecto
	Pairs      []Pair   `json:"pairs"`
}

// TrashConfig configura la papelera de sincronización: lo que se borra o se
// sobrescribe en un destino se guarda en .syncer/ antes de perderse.
type TrashConfig struct {
	Enabled       bool `json:"enabled"`
	RetentionDays int  `json:"retention_days"` // 0 = sin límite de tiempo
	MaxSizeMB     int  `json:"max_size_mb"`    // 0 = sin límite de tamaño
}

// DefaultTrash es la papelera por defecto: activada, 30 días y 5 GB.
func DefaultTrash() TrashConfig {
	return TrashConfig{Enabled: true, RetentionDays: 30, MaxSizeMB: 5120}
}

// TrashSettings devuelve la configuración de la papelera, o la de por defecto
// si el fichero no la tenía.
func (c Config) TrashSettings() TrashConfig {
	if c.Trash == nil {
		return DefaultTrash()
	}
	return *c.Trash
}

// Pair es un origen que se refleja en un destino.
type Pair struct {
	// ID lo asigna Syncer solo y no cambia aunque se renombre el par: el estado
	// guardado de cada par (base de datos) se identifica con él. No lo toques.
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name"`
	// Mode: "copy", "mirror" o "twoway". Vacío = el de siempre: "mirror" si Delete, si no "copy".
	Mode string `json:"mode,omitempty"`
	// Conflict, en modo twoway: "keep_both" (por defecto), "ask", "newer", "prefer_a" o "prefer_b".
	Conflict string `json:"conflict,omitempty"`
	Source      string   `json:"source"`
	Destination string   `json:"destination"`
	Delete      bool     `json:"delete"`           // borrar en el destino lo que ya no esté en el origen
	Paused      bool     `json:"paused"`           // si es true, este par no se sincroniza
	Ignore      []string `json:"ignore,omitempty"` // patrones solo de este par
}

// Default devuelve una configuración inicial sin pares.
func Default() Config {
	trash := DefaultTrash()
	return Config{
		Version:    CurrentVersion,
		DebounceMs: DefaultDebounceMs,
		Ignore:     append([]string(nil), DefaultIgnore...),
		Trash:      &trash,
		Pairs:      []Pair{},
	}
}

// DefaultPath es la ubicación estándar del fichero en el perfil del usuario:
// %AppData%\syncer\config.json en Windows, ~/.config/syncer/config.json en Linux.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "syncer", "config.json"), nil
}

func (c *Config) applyDefaults() {
	if c.Version == 0 {
		c.Version = CurrentVersion
	}
	if c.DebounceMs == 0 {
		c.DebounceMs = DefaultDebounceMs
	}
	if c.Trash == nil {
		trash := DefaultTrash()
		c.Trash = &trash
	}
}

// Load lee y valida el fichero. Rechaza campos desconocidos para detectar
// erratas (por ejemplo "destinaton"). Si el fichero no existe, el error
// cumple errors.Is(err, fs.ErrNotExist).
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("JSON no válido: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Save valida y guarda la configuración de forma atómica (fichero temporal
// y renombrado), para no dejar nunca un fichero a medias.
func Save(path string, c Config) error {
	c.applyDefaults()
	c.EnsureIDs() // también rellena los de la lista de pares que recibió quien llama
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Ignore == nil {
		c.Ignore = []string{}
	}
	if c.Pairs == nil {
		c.Pairs = []Pair{}
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func usable(p Pair) bool {
	return p.Source != "" && p.Destination != "" &&
		filepath.IsAbs(p.Source) && filepath.IsAbs(p.Destination)
}

// Validate comprueba la configuración y devuelve todos los problemas
// encontrados a la vez, no solo el primero.
func (c Config) Validate() error {
	var errs []error

	if c.Version != CurrentVersion {
		errs = append(errs, fmt.Errorf("versión de configuración %d no soportada (se esperaba %d)", c.Version, CurrentVersion))
	}
	if c.DebounceMs < minDebounceMs || c.DebounceMs > maxDebounceMs {
		errs = append(errs, fmt.Errorf("debounce_ms debe estar entre %d y %d (es %d)", minDebounceMs, maxDebounceMs, c.DebounceMs))
	}
	if err := ignore.Validate(c.Ignore); err != nil {
		errs = append(errs, fmt.Errorf("ignore global: %w", err))
	}
	if t := c.Trash; t != nil {
		if t.RetentionDays < 0 || t.RetentionDays > 3650 {
			errs = append(errs, fmt.Errorf("trash.retention_days debe estar entre 0 y 3650 (es %d)", t.RetentionDays))
		}
		if t.MaxSizeMB < 0 || t.MaxSizeMB > 10_000_000 {
			errs = append(errs, fmt.Errorf("trash.max_size_mb debe estar entre 0 y 10000000 (es %d)", t.MaxSizeMB))
		}
	}

	seen := make(map[string]bool)
	ids := make(map[string]bool)
	for i, p := range c.Pairs {
		label := fmt.Sprintf("par %d", i+1)
		if strings.TrimSpace(p.Name) != "" {
			label = fmt.Sprintf("par %q", p.Name)
		}

		key := strings.ToLower(strings.TrimSpace(p.Name))
		switch {
		case key == "":
			errs = append(errs, fmt.Errorf("%s: falta el nombre", label))
		case seen[key]:
			errs = append(errs, fmt.Errorf("%s: el nombre está repetido", label))
		default:
			seen[key] = true
		}

		if p.ID != "" {
			switch {
			case !validID(p.ID):
				errs = append(errs, fmt.Errorf("%s: identificador no válido %q (solo letras, números, - y _; hasta 64 caracteres)", label, p.ID))
			case ids[p.ID]:
				errs = append(errs, fmt.Errorf("%s: identificador repetido %q", label, p.ID))
			default:
				ids[p.ID] = true
			}
		}

		for _, f := range []struct{ what, value string }{
			{"source", p.Source},
			{"destination", p.Destination},
		} {
			switch {
			case f.value == "":
				errs = append(errs, fmt.Errorf("%s: falta %s", label, f.what))
			case !filepath.IsAbs(f.value):
				errs = append(errs, fmt.Errorf("%s: %s debe ser una ruta absoluta (es %q)", label, f.what, f.value))
			}
		}
		switch p.Mode {
		case "", ModeMirror, ModeCopy, ModeTwoWay:
		default:
			errs = append(errs, fmt.Errorf("%s: modo no válido %q (copy, mirror o twoway)", label, p.Mode))
		}
		switch p.Conflict {
		case "", ConflictKeepBoth, ConflictAsk, ConflictNewer, ConflictPreferA, ConflictPreferB:
		default:
			errs = append(errs, fmt.Errorf("%s: política de conflictos no válida %q (keep_both, ask, newer, prefer_a o prefer_b)", label, p.Conflict))
		}
		if usable(p) {
			if err := mirror.ValidateRoots(p.Source, p.Destination); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", label, err))
			}
		}
		if err := ignore.Validate(p.Ignore); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", label, err))
		}
	}

	// Entre pares: un destino no puede solaparse con el origen ni con el
	// destino de otro par (evita bucles y que dos pares se pisen). Dos pares
	// con el mismo origen sí están permitidos.
	for i := range c.Pairs {
		for j := i + 1; j < len(c.Pairs); j++ {
			a, b := c.Pairs[i], c.Pairs[j]
			if !usable(a) || !usable(b) {
				continue
			}
			checks := []struct{ x, y, what string }{
				{a.Destination, b.Source, "el destino del primero con el origen del segundo"},
				{b.Destination, a.Source, "el destino del segundo con el origen del primero"},
				{a.Destination, b.Destination, "los dos destinos"},
			}
			for _, ck := range checks {
				if err := mirror.ValidateRoots(ck.x, ck.y); err != nil {
					errs = append(errs, fmt.Errorf("los pares %q y %q se solapan: %s", a.Name, b.Name, ck.what))
				}
			}
		}
	}

	return errors.Join(errs...)
}

// EnsureIDs asigna un identificador estable a los pares que no lo tengan y
// devuelve true si cambió algo. Modifica los elementos de la lista de pares en
// su sitio.
func (c *Config) EnsureIDs() bool {
	used := make(map[string]bool, len(c.Pairs))
	for _, p := range c.Pairs {
		if p.ID != "" {
			used[p.ID] = true
		}
	}
	changed := false
	for i := range c.Pairs {
		if c.Pairs[i].ID != "" {
			continue
		}
		for {
			id := newID()
			if !used[id] {
				c.Pairs[i].ID = id
				used[id] = true
				break
			}
		}
		changed = true
	}
	return changed
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// Modos de sincronización de un par.
const (
	ModeCopy   = "copy"   // el destino recibe los cambios del origen; no se borra nada
	ModeMirror = "mirror" // el destino se hace igual que el origen, borrando lo que sobre
	ModeTwoWay = "twoway" // los cambios de cualquiera de las dos carpetas pasan a la otra
)

// Políticas de conflicto del modo bidireccional.
const (
	ConflictKeepBoth = "keep_both" // se conservan las dos versiones
	ConflictAsk      = "ask"       // no se toca nada y se avisa
	ConflictNewer    = "newer"     // gana la más reciente
	ConflictPreferA  = "prefer_a"  // gana siempre el origen
	ConflictPreferB  = "prefer_b"  // gana siempre el destino
)

// EffectiveMode devuelve el modo del par: el indicado, o, en configuraciones
// anteriores a los modos, "mirror" si borraba en el destino y "copy" si no.
func (p Pair) EffectiveMode() string {
	if p.Mode != "" {
		return p.Mode
	}
	if p.Delete {
		return ModeMirror
	}
	return ModeCopy
}
