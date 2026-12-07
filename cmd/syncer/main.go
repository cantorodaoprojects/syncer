// Comando syncer: sincroniza un directorio origen hacia un destino,
// una sola vez o vigilando cambios en tiempo real.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"syncer/internal/mirror"
	"syncer/internal/scan"
	"syncer/internal/watch"
)

func main() {
	src := flag.String("src", "", "directorio de origen")
	dst := flag.String("dst", "", "directorio de destino")
	del := flag.Bool("delete", false, "borrar en el destino lo que no exista en el origen")
	dry := flag.Bool("dry-run", false, "mostrar qué se haría sin tocar nada")
	watchMode := flag.Bool("watch", false, "quedarse vigilando el origen y sincronizar en cuanto haya cambios")
	debounce := flag.Duration("debounce", 500*time.Millisecond, "espera tras el último cambio antes de sincronizar (con -watch)")
	flag.Parse()

	if *src == "" || *dst == "" {
		flag.Usage()
		os.Exit(2)
	}
	if *watchMode && *dry {
		fmt.Fprintln(os.Stderr, "error: -watch y -dry-run no se pueden combinar")
		os.Exit(2)
	}
	if err := run(*src, *dst, *del, *dry, *watchMode, *debounce); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(src, dst string, deleteExtra, dryRun, watchMode bool, debounce time.Duration) error {
	if err := mirror.ValidateRoots(src, dst); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}

	if !watchMode {
		n, err := syncOnce(src, dst, deleteExtra, dryRun)
		if err != nil {
			return err
		}
		if n == 0 {
			fmt.Println("Todo sincronizado.")
		}
		return nil
	}

	// Ctrl+C cancela el contexto y el vigilante termina limpiamente.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	logf := func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	}
	onChange := func() error {
		_, err := syncOnce(src, dst, deleteExtra, false)
		return err
	}

	fmt.Printf("Vigilando %s -> %s (Ctrl+C para salir)\n", src, dst)
	if err := watch.Run(ctx, src, debounce, onChange, logf); err != nil {
		return err
	}
	fmt.Println("Detenido.")
	return nil
}

// syncOnce compara origen y destino y aplica (o simula) los cambios.
// Devuelve el número de acciones planificadas.
func syncOnce(src, dst string, deleteExtra, dryRun bool) (int, error) {
	srcScan, err := scan.Dir(src)
	if err != nil {
		return 0, fmt.Errorf("escaneando origen: %w", err)
	}
	dstScan, err := scan.Dir(dst)
	if err != nil {
		return 0, fmt.Errorf("escaneando destino: %w", err)
	}

	actions, conflicts := mirror.Plan(srcScan, dstScan, deleteExtra)
	for _, c := range conflicts {
		fmt.Printf("CONFLICTO (archivo en un lado, directorio en el otro; no se toca): %s\n", c)
	}
	if len(actions) == 0 {
		return 0, nil
	}

	if dryRun {
		for _, a := range actions {
			fmt.Printf("%s %s\n", a.Kind, a.Path)
		}
		fmt.Printf("%d acciones (simulación, no se ha tocado nada)\n", len(actions))
		return len(actions), nil
	}

	res := mirror.Apply(src, dst, actions, func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	})
	fmt.Printf("Hecho: %d directorios creados, %d archivos copiados, %d elementos borrados, %d errores\n",
		res.Created, res.Copied, res.Deleted, len(res.Errors))
	if len(res.Errors) > 0 {
		return len(actions), fmt.Errorf("%d acciones han fallado", len(res.Errors))
	}
	return len(actions), nil
}
