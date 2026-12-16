//go:build !windows

package openurl

func focus(string) bool { return false }
