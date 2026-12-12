//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

func avrdudePath(dir string) (string, string, error) {
	p, err := exec.LookPath("avrdude")
	if err != nil {
		return "", "", fmt.Errorf("avrdude is not installed on this computer")
	}
	return p, "", nil
}

func hideWindow(cmd *exec.Cmd) {}

func openBrowser(url string) {
	if runtime.GOOS == "darwin" {
		exec.Command("open", url).Start()
		return
	}
	exec.Command("xdg-open", url).Start()
}
