package main

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

//go:embed tools/avrdude.exe
var avrdudeExe []byte

//go:embed tools/avrdude.conf
var avrdudeConf []byte

func avrdudePath(dir string) (string, string, error) {
	exe := filepath.Join(dir, "avrdude.exe")
	conf := filepath.Join(dir, "avrdude.conf")
	if st, err := os.Stat(exe); err != nil || st.Size() != int64(len(avrdudeExe)) {
		if err := os.WriteFile(exe, avrdudeExe, 0o755); err != nil {
			return "", "", err
		}
	}
	if err := os.WriteFile(conf, avrdudeConf, 0o644); err != nil {
		return "", "", err
	}
	return exe, conf, nil
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func openBrowser(url string) {
	// Edge in "app" mode looks like a normal program window, no address bar.
	c := exec.Command("cmd", "/c", "start", "", "msedge", "--app="+url, "--window-size=1100,850")
	hideWindow(c)
	if c.Run() == nil {
		return
	}
	exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}
