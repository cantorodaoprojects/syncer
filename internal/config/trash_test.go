package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrashDefaults(t *testing.T) {
	if got := Default().TrashSettings(); got != DefaultTrash() {
		t.Errorf("Default().TrashSettings() = %+v, quería %+v", got, DefaultTrash())
	}
	var empty Config // sin sección trash: valores por defecto
	if got := empty.TrashSettings(); got != DefaultTrash() {
		t.Errorf("sin sección trash = %+v, quería %+v", got, DefaultTrash())
	}
	if d := DefaultTrash(); !d.Enabled || d.RetentionDays != 30 || d.MaxSizeMB != 5120 {
		t.Errorf("valores por defecto inesperados: %+v", d)
	}
}

func TestLoadAddsTrashDefaultsToOldFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"pairs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Trash == nil || *cfg.Trash != DefaultTrash() {
		t.Errorf("trash = %+v, quería los valores por defecto", cfg.Trash)
	}
}

func TestExplicitlyDisabledTrashSurvivesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	cfg.Trash = &TrashConfig{Enabled: false, RetentionDays: 7}

	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Trash == nil || got.Trash.Enabled || got.Trash.RetentionDays != 7 {
		t.Errorf("trash = %+v: una papelera desactivada a propósito debe seguir desactivada", got.Trash)
	}
}

func TestValidateTrash(t *testing.T) {
	cases := []struct {
		name string
		t    TrashConfig
		bad  bool
	}{
		{"valores normales", TrashConfig{Enabled: true, RetentionDays: 30, MaxSizeMB: 100}, false},
		{"sin límites", TrashConfig{Enabled: true}, false},
		{"días negativos", TrashConfig{RetentionDays: -1}, true},
		{"demasiados días", TrashConfig{RetentionDays: 4000}, true},
		{"tamaño negativo", TrashConfig{MaxSizeMB: -5}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := Default()
			tc := c.t
			cfg.Trash = &tc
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
