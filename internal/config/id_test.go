package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureIDsAssignsUniqueIDsAndKeepsExisting(t *testing.T) {
	cfg := Default()
	cfg.Pairs = []Pair{
		{Name: "a"},
		{Name: "b", ID: "fijo-1"},
		{Name: "c"},
	}

	if !cfg.EnsureIDs() {
		t.Fatal("debería haber asignado identificadores")
	}
	seen := map[string]bool{}
	for _, p := range cfg.Pairs {
		if p.ID == "" {
			t.Errorf("el par %q sigue sin identificador", p.Name)
		}
		if seen[p.ID] {
			t.Errorf("identificador repetido: %q", p.ID)
		}
		seen[p.ID] = true
	}
	if cfg.Pairs[1].ID != "fijo-1" {
		t.Errorf("un identificador existente no debe cambiar: %q", cfg.Pairs[1].ID)
	}
	if cfg.EnsureIDs() {
		t.Error("la segunda llamada no debería cambiar nada")
	}
}

func TestSaveAssignsIDsAndTheyPersist(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "config.json")
	cfg := Default()
	cfg.Pairs = []Pair{{Name: "p", Source: filepath.Join(base, "o"), Destination: filepath.Join(base, "d")}}

	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Pairs[0].ID == "" {
		t.Fatal("Save debería haber asignado un identificador")
	}

	// Guardar de nuevo no lo cambia, aunque se renombre el par.
	id := got.Pairs[0].ID
	got.Pairs[0].Name = "otro-nombre"
	if err := Save(path, got); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Pairs[0].ID != id {
		t.Errorf("el identificador cambió al renombrar: %q → %q", id, again.Pairs[0].ID)
	}
}

func TestValidateIDs(t *testing.T) {
	base := t.TempDir()
	p := func(name, id string) Pair {
		return Pair{Name: name, ID: id, Source: filepath.Join(base, name, "o"), Destination: filepath.Join(base, name, "d")}
	}
	cases := []struct {
		name  string
		pairs []Pair
		bad   bool
	}{
		{"sin identificador", []Pair{p("a", "")}, false},
		{"identificadores correctos", []Pair{p("a", "abc123"), p("b", "x_y-z")}, false},
		{"repetido", []Pair{p("a", "igual"), p("b", "igual")}, true},
		{"caracteres no válidos", []Pair{p("a", "con espacio")}, true},
		{"con barra", []Pair{p("a", "a/b")}, true},
		{"demasiado largo", []Pair{p("a", strings.Repeat("a", 65))}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			cfg.Pairs = c.pairs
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
