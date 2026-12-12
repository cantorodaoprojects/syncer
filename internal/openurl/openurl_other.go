//go:build !windows

package openurl

import (
	"fmt"
	"os/exec"
	"runtime"
)

func open(url string) error {
	switch runtime.GOOS {
	case "linux":
		return start(exec.Command("xdg-open", url))
	case "darwin":
		return start(exec.Command("open", url))
	}
	return fmt.Errorf("no sé abrir el navegador en %s", runtime.GOOS)
}
