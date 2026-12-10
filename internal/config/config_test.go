package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("la configuración por defecto debería ser válida: %v", err)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "subcarpeta", "config.json") // Save debe crear la carpeta

	cfg := Default()
	cfg.DebounceMs = 250
	cfg.Pairs = []Pair{
		{Name: "docs", Source: filepath.Join(base, "a"), Destination: filepath.Join(base, "b"), Delete: true},
		{Name: "fotos", Source: filepath.Join(base, "c"), Destination: filepath.Join(base, "d"), Paused: true, Ignore: []string{"*.raw"}},
	}

	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cfg) {
		t.Errorf("tras guardar y cargar:\n got  %+v\n want %+v", got, cfg)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("quedan %d ficheros en la carpeta de configuración, quería 1", len(entries))
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "no-existe.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, quería fs.ErrNotExist", err)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"pairs":[],"destinaton":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("un campo desconocido debería dar error")
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"pairs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != CurrentVersion || cfg.DebounceMs != DefaultDebounceMs {
		t.Errorf("valores por defecto no aplicados: %+v", cfg)
	}
}

func TestValidate(t *testing.T) {
	base := t.TempDir()
	p := func(name string) string { return filepath.Join(base, name) }
	pair := func(name, src, dst string) Pair { return Pair{Name: name, Source: src, Destination: dst} }

	cases := []struct {
		name  string
		pairs []Pair
		mod   func(*Config)
		bad   bool
	}{
		{name: "un par correcto", pairs: []Pair{pair("a", p("s1"), p("d1"))}},
		{name: "mismo origen, destinos distintos", pairs: []Pair{pair("a", p("s"), p("d1")), pair("b", p("s"), p("d2"))}},
		{name: "sin nombre", pairs: []Pair{pair("", p("s"), p("d"))}, bad: true},
		{name: "nombre repetido (sin mayúsculas)", pairs: []Pair{pair("A", p("s1"), p("d1")), pair("a", p("s2"), p("d2"))}, bad: true},
		{name: "ruta relativa", pairs: []Pair{pair("a", "relativa", p("d"))}, bad: true},
		{name: "sin destino", pairs: []Pair{pair("a", p("s"), "")}, bad: true},
		{name: "destino dentro del origen", pairs: []Pair{pair("a", p("s"), filepath.Join(p("s"), "d"))}, bad: true},
		{name: "mismo destino en dos pares", pairs: []Pair{pair("a", p("s1"), p("d")), pair("b", p("s2"), p("d"))}, bad: true},
		{name: "destino de uno es origen de otro", pairs: []Pair{pair("a", p("s1"), p("d1")), pair("b", p("d1"), p("d2"))}, bad: true},
		{name: "patrón no válido en un par", pairs: []Pair{{Name: "a", Source: p("s"), Destination: p("d"), Ignore: []string{"["}}}, bad: true},
		{name: "patrón global no válido", mod: func(c *Config) { c.Ignore = []string{"["} }, bad: true},
		{name: "debounce demasiado bajo", mod: func(c *Config) { c.DebounceMs = 5 }, bad: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.Pairs = c.pairs
			if c.mod != nil {
				c.mod(&cfg)
			}
			err := cfg.Validate()
			if c.bad && err == nil {
				t.Error("debería dar error")
			}
			if !c.bad && err != nil {
				t.Errorf("no debería dar error: %v", err)
			}
		})
	}
}

func TestValidateReportsAllProblems(t *testing.T) {
	cfg := Default()
	cfg.DebounceMs = 5
	cfg.Pairs = []Pair{{Name: "", Source: "rel", Destination: ""}}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("debería dar error")
	}
	// Debe informar de varios problemas a la vez, no solo del primero.
	if n := len(strings.Split(err.Error(), "\n")); n < 3 {
		t.Errorf("quería al menos 3 problemas, hay %d: %v", n, err)
	}
}
