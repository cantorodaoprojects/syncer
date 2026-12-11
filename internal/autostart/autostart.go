// Package autostart registra (o quita) el arranque automático del proceso en
// segundo plano al iniciar la sesión del usuario:
//   - Windows: valor en HKCU\Software\Microsoft\Windows\CurrentVersion\Run
//   - Linux: servicio de usuario de systemd (~/.config/systemd/user)
//
// Cada plataforma implementa:
//
//	Install(exe string, args ...string) error
//	Uninstall() error
//	Check() (Status, error)
package autostart

import (
	"errors"
	"strings"
)

// ErrUnsupported se devuelve en sistemas sin implementación.
var ErrUnsupported = errors.New("el arranque automático no está soportado en este sistema")

// Status describe el estado del arranque automático.
type Status struct {
	Installed bool
	Detail    string // comando registrado o ruta del servicio
}

// systemdQuote entrecomilla un argumento para un fichero de unidad de systemd.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	return `"` + r.Replace(s) + `"`
}

// unitFile genera el servicio de usuario de systemd. Se compila en todas las
// plataformas para poder probarlo en cualquiera.
func unitFile(exe string, args []string) string {
	parts := []string{systemdQuote(exe)}
	for _, a := range args {
		parts = append(parts, systemdQuote(a))
	}

	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Syncer: sincronizador de carpetas\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("ExecStart=" + strings.Join(parts, " ") + "\n")
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=5\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}
