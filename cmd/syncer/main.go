// Comando syncer: sincroniza carpetas origen -> destino desde la línea de
// comandos y gestiona el arranque automático del proceso en segundo plano
// (syncerd).
//
// Usos:
//   - Un solo par:            syncer -src A -dst B [-watch] ...
//   - Pares de la config:     syncer [-config ruta] [-dry-run]
//   - Crear configuración:    syncer -init
//   - Arranque automático:    syncer -install | -uninstall | -status
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"syncer/internal/autostart"
	"syncer/internal/config"
	"syncer/internal/daemon"
	"syncer/internal/engine"
	"syncer/internal/instance"
	"syncer/internal/logfile"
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
	install := flag.Bool("install", false, "instalar el arranque automático de syncerd al iniciar sesión")
	uninstall := flag.Bool("uninstall", false, "quitar el arranque automático de syncerd")
	status := flag.Bool("status", false, "mostrar si syncerd está instalado y en ejecución")
	flag.Parse()

	var err error
	switch {
	case *install:
		err = runInstall(*cfgPath)
	case *uninstall:
		err = runUninstall()
	case *status:
		err = runStatus(*cfgPath)
	case *src != "" || *dst != "":
		if *src == "" || *dst == "" {
			fmt.Fprintln(os.Stderr, "error: hay que indicar -src y -dst a la vez")
			os.Exit(2)
		}
		if *watchMode && *dry {
			fmt.Fprintln(os.Stderr, "error: -watch y -dry-run no se pueden combinar")
			os.Exit(2)
		}
		err = runSingle(*src, *dst, *del, *dry, *watchMode, *debounce)
	default:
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
	job = job.WithTrash(engine.TrashPolicy(config.DefaultTrash()))

	if !watchMode {
		n, err := job.SyncOnce(context.Background(), dryRun, logf)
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
	if initCfg {
		if path == "" {
			p, err := config.DefaultPath()
			if err != nil {
				return err
			}
			path = p
		}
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

	resolved, cfg, jobs, err := daemon.LoadJobs(path)
	if err != nil {
		return err
	}

	if dryRun {
		for _, j := range jobs {
			n, err := j.SyncOnce(context.Background(), true, j.Prefixed(logf))
			if err != nil {
				fmt.Fprintf(os.Stderr, "[%s] error: %v\n", j.Name, err)
				continue
			}
			if n == 0 {
				fmt.Printf("[%s] Todo sincronizado.\n", j.Name)
			}
		}
		return nil
	}

	release, err := instance.Acquire("syncer")
	if errors.Is(err, instance.ErrAlreadyRunning) {
		return errors.New("ya hay otra instancia de syncer en ejecución (¿el proceso en segundo plano? mira: syncer -status)")
	}
	if err != nil {
		return err
	}
	defer release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fmt.Printf("Configuración: %s\n", resolved)
	fmt.Printf("Vigilando %d pares (Ctrl+C para salir)\n", len(jobs))
	debounce := time.Duration(cfg.DebounceMs) * time.Millisecond
	if err := engine.RunAll(ctx, jobs, debounce, logf); err != nil {
		return err
	}
	fmt.Println("Detenido.")
	return nil
}

// daemonExe localiza syncerd junto al ejecutable actual.
func daemonExe() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	name := "syncerd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(filepath.Dir(exe), name)
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("no encuentro %s junto a syncer. Compila los dos programas (scripts/build.ps1 en Windows, scripts/build.sh en Linux) y ejecuta el syncer de la carpeta bin, no con go run", p)
	}
	return p, nil
}

func runInstall(cfgPath string) error {
	exe, err := daemonExe()
	if err != nil {
		return err
	}
	var args []string
	if cfgPath != "" {
		abs, err := filepath.Abs(cfgPath)
		if err != nil {
			return err
		}
		args = []string{"-config", abs}
	}
	if err := autostart.Install(exe, args...); err != nil {
		return err
	}

	fmt.Printf("Arranque automático instalado: %s\n", exe)
	if runtime.GOOS == "windows" {
		fmt.Println("Se iniciará la próxima vez que abras sesión. Para arrancarlo ahora:")
		fmt.Printf("  Start-Process \"%s\"\n", exe)
	} else {
		fmt.Println("Ya está en marcha y arrancará con tu sesión.")
	}
	if lp, err := logfile.DefaultPath(); err == nil {
		fmt.Printf("Log: %s\n", lp)
	}
	return nil
}

func runUninstall() error {
	if err := autostart.Uninstall(); err != nil {
		return err
	}
	fmt.Println("Arranque automático desinstalado.")
	if runtime.GOOS == "windows" {
		fmt.Println("Si syncerd sigue en ejecución, páralo con: Stop-Process -Name syncerd")
	}
	return nil
}

func runStatus(cfgPath string) error {
	st, err := autostart.Check()
	if err != nil {
		return err
	}
	if st.Installed {
		fmt.Printf("Arranque automático: instalado (%s)\n", st.Detail)
	} else {
		fmt.Println("Arranque automático: no instalado")
	}

	release, err := instance.Acquire("syncer")
	switch {
	case errors.Is(err, instance.ErrAlreadyRunning):
		fmt.Println("En ejecución: sí")
	case err != nil:
		return err
	default:
		release()
		fmt.Println("En ejecución: no")
	}

	if cfgPath == "" {
		if p, err := config.DefaultPath(); err == nil {
			cfgPath = p
		}
	}
	fmt.Printf("Configuración: %s\n", cfgPath)
	if lp, err := logfile.DefaultPath(); err == nil {
		fmt.Printf("Log: %s\n", lp)
	}
	return nil
}
