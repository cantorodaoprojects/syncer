//go:build !windows && !linux

package autostart

// Install no está soportado en este sistema.
func Install(exe string, args ...string) error { return ErrUnsupported }

// Uninstall no está soportado en este sistema.
func Uninstall() error { return ErrUnsupported }

// Check no está soportado en este sistema.
func Check() (Status, error) { return Status{}, ErrUnsupported }
