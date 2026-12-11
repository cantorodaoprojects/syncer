// Package daemon carga la configuración y ejecuta todos los pares activos.
// Lo comparten el comando syncer (modo configuración) y el proceso en
// segundo plano syncerd.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"syncer/internal/config"
	"syncer/internal/engine"
)

// LoadJobs carga la configuración (cfgPath vacío = la ruta por defecto) y
// prepara un trabajo por cada par no pausado. Devuelve también la ruta usada.
func LoadJobs(cfgPath string) (string, config.Config, []engine.Job, error) {
	path := cfgPath
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return "", config.Config{}, nil, err
		}
		path = p
	}

	cfg, err := config.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, config.Config{}, nil, fmt.Errorf("no existe %s; créalo con: syncer -init (%w)", path, err)
	}
	if err != nil {
		return path, config.Config{}, nil, fmt.Errorf("configuración %s:\n%w", path, err)
	}

	jobs, err := engine.JobsFromConfig(cfg)
	if err != nil {
		return path, cfg, nil, err
	}
	if len(jobs) == 0 {
		return path, cfg, nil, fmt.Errorf("no hay pares activos en %s (añade alguno o quita \"paused\")", path)
	}
	return path, cfg, jobs, nil
}

// Run vigila todos los pares activos hasta que ctx se cancele.
func Run(ctx context.Context, cfgPath string, logf engine.Logf) error {
	path, cfg, jobs, err := LoadJobs(cfgPath)
	if err != nil {
		return err
	}
	logf("Configuración: %s", path)
	logf("Vigilando %d pares", len(jobs))
	debounce := time.Duration(cfg.DebounceMs) * time.Millisecond
	return engine.RunAll(ctx, jobs, debounce, logf)
}
