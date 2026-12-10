// Package ignore decide qué rutas se excluyen de la sincronización
// según una lista de patrones tipo glob.
//
// Reglas de los patrones (separador siempre "/"):
//   - Sin "/" (p. ej. "*.tmp"): se compara con el nombre de cada archivo o
//     carpeta, a cualquier profundidad.
//   - Con "/" en medio o al principio (p. ej. "docs/*.bak", "/build"): se
//     compara con la ruta completa relativa al origen.
//   - Con "/" al final (p. ej. "node_modules/"): solo coincide con carpetas.
//   - Si una carpeta se ignora, se ignora todo su contenido.
//   - No se admite "**". En Windows se ignoran mayúsculas y minúsculas.
package ignore

import (
	"errors"
	"fmt"
	"path"
	"runtime"
	"strings"
)

type pattern struct {
	glob     string
	dirOnly  bool
	anchored bool
}

// Matcher decide si una ruta debe ignorarse. El valor nil no ignora nada.
type Matcher struct {
	patterns []pattern
	fold     bool
}

func parse(raw string) (pattern, error) {
	g := strings.TrimSpace(raw)
	var p pattern
	if strings.Contains(g, `\`) {
		return pattern{}, fmt.Errorf("patrón %q: usa / como separador, no \\", raw)
	}
	if strings.HasSuffix(g, "/") {
		p.dirOnly = true
		g = strings.TrimSuffix(g, "/")
	}
	p.anchored = strings.Contains(g, "/")
	g = strings.TrimPrefix(g, "/")
	if g == "" {
		return pattern{}, fmt.Errorf("patrón %q vacío", raw)
	}
	if _, err := path.Match(g, ""); err != nil {
		return pattern{}, fmt.Errorf("patrón %q no válido: %w", raw, err)
	}
	p.glob = g
	return p, nil
}

// Validate comprueba todos los patrones y devuelve todos los errores juntos.
func Validate(patterns []string) error {
	var errs []error
	for _, raw := range patterns {
		if _, err := parse(raw); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// New construye un Matcher a partir de una lista de patrones.
func New(patterns []string) (*Matcher, error) {
	m := &Matcher{fold: runtime.GOOS == "windows"}
	for _, raw := range patterns {
		p, err := parse(raw)
		if err != nil {
			return nil, err
		}
		if m.fold {
			p.glob = strings.ToLower(p.glob)
		}
		m.patterns = append(m.patterns, p)
	}
	return m, nil
}

// Match indica si la ruta relativa rel (con "/" como separador) debe ignorarse.
func (m *Matcher) Match(rel string, isDir bool) bool {
	if m == nil {
		return false
	}
	name := path.Base(rel)
	for _, p := range m.patterns {
		if p.dirOnly && !isDir {
			continue
		}
		subject := name
		if p.anchored {
			subject = rel
		}
		if m.fold {
			subject = strings.ToLower(subject)
		}
		if ok, _ := path.Match(p.glob, subject); ok {
			return true
		}
	}
	return false
}
