// Package tray muestra el icono de syncer en la bandeja del sistema, con su
// menú: abrir la interfaz, pausar o reanudar y salir.
package tray

import (
	"embed"
	"runtime"
	"time"

	"fyne.io/systray"

	"syncer/internal/manager"
)

//go:embed icons/*
var iconFS embed.FS

// Callbacks conecta el icono con el resto de la aplicación.
type Callbacks struct {
	Status func() manager.Status
	Pause  func()
	Resume func()
	Open   func()
}

var stateLabel = map[string]string{
	manager.StateIdle:    "al día",
	manager.StateSyncing: "sincronizando…",
	manager.StatePaused:  "en pausa",
	manager.StateError:   "error",
}

func iconFor(state string) []byte {
	ext := ".png"
	if runtime.GOOS == "windows" {
		ext = ".ico"
	}
	b, err := iconFS.ReadFile("icons/" + state + ext)
	if err != nil {
		return nil
	}
	return b
}

// Run muestra el icono y bloquea hasta que el usuario elige «Salir» o se
// llama a Quit. Debe ejecutarse en la goroutine principal.
func Run(cb Callbacks, onExit func()) {
	systray.Run(func() { onReady(cb) }, onExit)
}

// Quit retira el icono y hace que Run termine.
func Quit() {
	systray.Quit()
}

func onReady(cb Callbacks) {
	systray.SetTitle("Syncer")
	systray.SetOnTapped(cb.Open) // clic izquierdo: abrir la interfaz

	mStatus := systray.AddMenuItem("Syncer", "")
	mStatus.Disable()
	systray.AddSeparator()
	mOpen := systray.AddMenuItem("Abrir Syncer…", "Ver y editar las carpetas sincronizadas")
	mPause := systray.AddMenuItem("Pausar sincronización", "")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Salir", "Cerrar Syncer")

	lastState := ""
	lastPaused := false
	first := true
	refresh := func() {
		st := cb.Status()
		if st.State != lastState {
			lastState = st.State
			if b := iconFor(st.State); b != nil {
				systray.SetIcon(b)
			}
			label := "Syncer: " + stateLabel[st.State]
			mStatus.SetTitle(label)
			systray.SetTooltip(label)
		}
		if first || st.Paused != lastPaused {
			first = false
			lastPaused = st.Paused
			if st.Paused {
				mPause.SetTitle("Reanudar sincronización")
			} else {
				mPause.SetTitle("Pausar sincronización")
			}
		}
	}
	refresh()

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				refresh()
			case <-mOpen.ClickedCh:
				cb.Open()
			case <-mPause.ClickedCh:
				if cb.Status().Paused {
					cb.Resume()
				} else {
					cb.Pause()
				}
				refresh()
			case <-mQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}
