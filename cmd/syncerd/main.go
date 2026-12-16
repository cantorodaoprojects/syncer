// Comando syncerd: la aplicación en segundo plano. Sincroniza los pares de la
// configuración, muestra el icono de la bandeja, sirve la interfaz web local
// y escribe su actividad en un fichero de log. No muestra ninguna ventana (en
// Windows se compila con -H=windowsgui; ver scripts/).
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"syncer/internal/api"
	"syncer/internal/instance"
	"syncer/internal/logfile"
	"syncer/internal/manager"
	"syncer/internal/openurl"
	"syncer/internal/state"
	"syncer/internal/tray"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfgPath := flag.String("config", "", "ruta del fichero de configuración (por defecto, el de tu usuario)")
	noTray := flag.Bool("no-tray", false, "no mostrar el icono de la bandeja (para servidores sin escritorio)")
	flag.Parse()

	logPath, err := logfile.DefaultPath()
	if err != nil {
		return 1
	}
	open := logfile.Open
	if runtime.GOOS == "windows" {
		open = logfile.OpenUTF8BOM // para que PowerShell y el Bloc de notas lean bien las tildes
	}
	lw, err := open(logPath, 5<<20, 3) // 5 MB, 3 copias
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

	var mopts []manager.Option
	if sp, err := state.DefaultPath(); err != nil {
		logf("AVISO: no se pudo localizar la carpeta del estado: %v", err)
	} else {
		mopts = append(mopts, manager.WithStatePath(sp))
	}
	mgr, err := manager.New(*cfgPath, logf, mopts...)
	if err != nil {
		logf("ERROR: %v", err)
		return 1
	}
	logf("Configuración: %s", mgr.Path())
	if err := mgr.Start(); err != nil {
		logf("ERROR: %v", err)
		return 1
	}
	defer mgr.Close()

	srv, err := api.New(mgr, logf)
	if err != nil {
		logf("ERROR: no se pudo abrir la interfaz local: %v", err)
		return 1
	}
	defer srv.Close()

	// Un clic en el icono trae al frente la ventana si ya está abierta (Windows);
	// si no, abre una. Los clics repetidos mientras se abre se ignoran.
	var openMu sync.Mutex
	var lastOpen time.Time
	openUI := func() {
		openMu.Lock()
		defer openMu.Unlock()
		if time.Since(lastOpen) < 3*time.Second {
			return
		}
		if openurl.FocusWindow("Syncer") {
			return
		}
		lastOpen = time.Now()
		if err := openurl.Open(srv.URL()); err != nil {
			logf("ERROR abriendo la interfaz: %v", err)
		}
	}
	if len(mgr.Config().Pairs) == 0 {
		go openUI() // primera vez: enseñar la interfaz para añadir carpetas
	}

	if *noTray {
		logf("Sin icono de bandeja. Interfaz: %s", srv.URL())
		<-ctx.Done()
	} else {
		go func() {
			<-ctx.Done()
			tray.Quit()
		}()
		tray.Run(tray.Callbacks{
			Status: mgr.Status,
			Pause:  mgr.Pause,
			Resume: func() {
				if err := mgr.Resume(); err != nil {
					logf("ERROR al reanudar: %v", err)
				}
			},
			Open: openUI,
		}, func() {})
	}

	logf("syncerd detenido")
	return 0
}
