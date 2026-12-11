package daemon

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"syncer/internal/config"
)

func TestLoadJobsSkipsPausedPairs(t *testing.T) {
	base := t.TempDir()
	cfg := config.Default()
	cfg.Pairs = []config.Pair{
		{Name: "a", Source: filepath.Join(base, "s1"), Destination: filepath.Join(base, "d1")},
		{Name: "b", Source: filepath.Join(base, "s2"), Destination: filepath.Join(base, "d2"), Paused: true},
	}
	path := filepath.Join(base, "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}

	gotPath, _, jobs, err := LoadJobs(path)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != path {
		t.Errorf("ruta = %q, quería %q", gotPath, path)
	}
	if len(jobs) != 1 || jobs[0].Name != "a" {
		t.Errorf("trabajos = %+v, quería solo el par %q", jobs, "a")
	}
}

func TestLoadJobsMissingFile(t *testing.T) {
	_, _, _, err := LoadJobs(filepath.Join(t.TempDir(), "no-existe.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, quería fs.ErrNotExist", err)
	}
}

func TestLoadJobsWithoutActivePairs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, config.Default()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadJobs(path); err == nil {
		t.Error("sin pares activos debería dar error")
	}
}
