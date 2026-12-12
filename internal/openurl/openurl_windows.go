//go:build windows

package openurl

import (
	"os"
	"os/exec"
	"path/filepath"
)

func open(url string) error {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if base == "" {
			continue
		}
		edge := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, err := os.Stat(edge); err == nil {
			return start(exec.Command(edge, "--app="+url))
		}
	}
	return start(exec.Command("rundll32", "url.dll,FileProtocolHandler", url))
}
