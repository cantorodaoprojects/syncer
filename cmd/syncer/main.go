// Comando syncer: sincroniza carpetas origen -> destino.
//
// Dos modos de uso:
//   - Un solo par por línea de comandos: syncer -src A -dst B [-watch] ...
//   - Varios pares desde el fichero de configuración: syncer [-config ruta]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"time"

	"syncer/internal/config"
	"syncer/internal/engine"
)

func logf(format string, args ...any) {
	fmt.Printf(format+"\n", args...)
}

func main() {
	src := flag.String("src", "", "modo un par: directorio de origen")
	dst := flag.String("dst", "", "modo un par: directorio de destino")
	del := flag.Bool("delete", false, "modo un par: borrar en el destino lo que no exista en el origen")
	watchMode := flag.Bool("watch", false, "modo un par: quedarse vigilando el origen")
	debounce := flag.Duration("debounce", 500*time.Millisecond, "modo un par: espera tras el último cambio antes de sincronizar")
	dry := flag.Bool("dry-run", false, "mostrar qué se haría sin tocar nada")
	cfgPath := flag.String("config", "", "ruta del fichero de configuración (por defecto, el de tu usuario)")
	initCfg := flag.Bool("init", false, "crear un fichero de configuración inicial y salir")
	flag.Parse()

	var err error
	if *src != "" || *dst != "" {
		if *src == "" || *dst == "" {
			fmt.Fprintln(os.Stderr, "error: hay que indicar -src y -dst a la vez")
			os.Exit(2)
		}
		if *watchMode && *dry {
			fmt.Fprintln(os.Stderr, "error: -watch y -dry-run no se pueden combinar")
			os.Exit(2)
		}
		err = runSingle(*src, *dst, *del, *dry, *watchMode, *debounce)
	} else {
		err = runConfig(*cfgPath, *initCfg, *dry)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// runSingle sincroniza un único par indicado por línea de comandos.
func runSingle(src, dst string, deleteExtra, dryRun, watchMode bool, debounce time.Duration) error {
	job, err := engine.NewJob(
		config.Pair{Name: "cli", Source: src, Destination: dst, Delete: deleteExtra},
		config.DefaultIgnore,
	)
	if err != nil {
		return err
	}

	if !watchMode {
		n, err := job.SyncOnce(dryRun, logf)
		if err != nil {
			return err
		}
		if n == 0 {
			fmt.Println("Todo sincronizado.")
		}
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fmt.Printf("Vigilando %s -> %s (Ctrl+C para salir)\n", src, dst)
	if err := job.Watch(ctx, debounce, logf); err != nil {
		return err
	}
	fmt.Println("Detenido.")
	return nil
}

// runConfig sincroniza todos los pares activos del fichero de configuración.
func runConfig(path string, initCfg, dryRun bool) error {
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return err
		}
		path = p
	}

	if initCfg {
		if _, err := os.Stat(path); err == nil {
			fmt.Printf("Ya existe: %s\n", path)
			return nil
		}
		if err := config.Save(path, config.Default()); err != nil {
			return err
		}
		fmt.Printf("Creado: %s\n", path)
		fmt.Println("Añade tus pares editándolo (en Windows usa / en las rutas, p. ej. D:/mnt/origen) y vuelve a ejecutar syncer.")
		return nil
	}

	cfg, err := config.Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no existe %s; créalo con: syncer -init", path)
	}
	if err != nil {
		return fmt.Errorf("configuración %s:\n%w", path, err)
	}

	jobs, err := engine.JobsFromConfig(cfg)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return fmt.Errorf("no hay pares activos en %s (añade alguno o quita \"paused\")", path)
	}

	if dryRun {
		for _, j := range jobs {
			if _, err := j.SyncOnce(true, j.Prefixed(logf)); err != nil {
				fmt.Fprintf(os.Stderr, "[%s] error: %v\n", j.Name, err)
			}
		}
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fmt.Printf("Configuración: %s\n", path)
	fmt.Printf("Vigilando %d pares (Ctrl+C para salir)\n", len(jobs))
	debounce := time.Duration(cfg.DebounceMs) * time.Millisecond
	if err := engine.RunAll(ctx, jobs, debounce, logf); err != nil {
		return err
	}
	fmt.Println("Detenido.")
	return nil
}
