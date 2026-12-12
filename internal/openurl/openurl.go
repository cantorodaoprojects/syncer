// Package openurl abre una dirección web en el navegador del usuario.
package openurl

import "os/exec"

// Open abre url. En Windows usa, si existe, una ventana de Edge en modo
// aplicación (sin pestañas ni barra de direcciones); si no, el navegador
// predeterminado.
func Open(url string) error {
	return open(url)
}

// start lanza el comando sin esperar y libera sus recursos al terminar.
func start(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
