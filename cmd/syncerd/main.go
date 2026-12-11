// Comando syncerd: el proceso en segundo plano. Sincroniza todos los pares de
// la configuración, escribe su actividad en un fichero de log y no muestra
// ninguna ventana (en Windows se compila con -H=windowsgui; ver scripts/).
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"syncer/internal/daemon"
	"syncer/internal/instance"
	"syncer/internal/logfile"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfgPath := flag.String("config", "", "ruta del fichero de configuración (por defecto, el de tu usuario)")
	flag.Parse()

	logPath, err := logfile.DefaultPath()
	if err != nil {
		return 1
	}
	lw, err := logfile.Open(logPath, 5<<20, 3) // 5 MB, 3 copias
	if err != nil {
		return 1
	}
	defer lw.Close()

	// Primero el fichero; la consola (si la hay) es un extra que puede fallar.
	logf := logfile.NewLogf(io.MultiWriter(lw, os.Stdout))

	release, err := instance.Acquire("syncer")
	if errors.Is(err, instance.ErrAlreadyRunning) {
		logf("Ya hay otra instancia de syncer en ejecución; salgo.")
		return 0
	}
	if err != nil {
		logf("ERROR: no se pudo comprobar si ya hay otra instancia: %v", err)
		return 1
	}
	defer release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logf("syncerd iniciado")
	if err := daemon.Run(ctx, *cfgPath, logf); err != nil {
		logf("ERROR: %v", err)
		return 1
	}
	logf("syncerd detenido")
	return 0
}
