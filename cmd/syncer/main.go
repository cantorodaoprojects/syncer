// Comando syncer: sincroniza una vez un directorio origen hacia un destino.
package main

import (
	"flag"
	"fmt"
	"os"

	"syncer/internal/mirror"
	"syncer/internal/scan"
)

func main() {
	src := flag.String("src", "", "directorio de origen")
	dst := flag.String("dst", "", "directorio de destino")
	del := flag.Bool("delete", false, "borrar en el destino lo que no exista en el origen")
	dry := flag.Bool("dry-run", false, "mostrar qué se haría sin tocar nada")
	flag.Parse()

	if *src == "" || *dst == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*src, *dst, *del, *dry); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(src, dst string, deleteExtra, dryRun bool) error {
	if err := mirror.ValidateRoots(src, dst); err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}

	srcScan, err := scan.Dir(src)
	if err != nil {
		return fmt.Errorf("escaneando origen: %w", err)
	}
	dstScan, err := scan.Dir(dst)
	if err != nil {
		return fmt.Errorf("escaneando destino: %w", err)
	}

	actions, conflicts := mirror.Plan(srcScan, dstScan, deleteExtra)
	for _, c := range conflicts {
		fmt.Printf("CONFLICTO (archivo en un lado, directorio en el otro; no se toca): %s\n", c)
	}

	if len(actions) == 0 {
		fmt.Println("Todo sincronizado.")
		return nil
	}

	if dryRun {
		for _, a := range actions {
			fmt.Printf("%s %s\n", a.Kind, a.Path)
		}
		fmt.Printf("%d acciones (simulación, no se ha tocado nada)\n", len(actions))
		return nil
	}

	res := mirror.Apply(src, dst, actions, func(format string, args ...any) {
		fmt.Printf(format+"\n", args...)
	})
	fmt.Printf("Hecho: %d directorios creados, %d archivos copiados, %d elementos borrados, %d errores\n",
		res.Created, res.Copied, res.Deleted, len(res.Errors))
	if len(res.Errors) > 0 {
		return fmt.Errorf("%d acciones han fallado", len(res.Errors))
	}
	return nil
}
