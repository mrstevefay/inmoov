package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed fw/uno.hex
var unoHex []byte

//go:embed fw/mega.hex
var megaHex []byte

type flashTry struct {
	label, programmer, chip, baud, hex string
}

var (
	tryUno  = flashTry{"Uno / Nano", "arduino", "atmega328p", "115200", "uno.hex"}
	tryNano = flashTry{"Nano (older type)", "arduino", "atmega328p", "57600", "uno.hex"}
	tryMega = flashTry{"Mega", "wiring", "atmega2560", "115200", "mega.hex"}
)

// flashPlan picks which board types to try. Genuine Arduinos say what they
// are; clones do not, so we try each in turn. A wrong guess is harmless:
// the board simply does not answer and nothing is written.
func flashPlan(p PortInfo) []flashTry {
	if p.VID == "2341" || p.VID == "2A03" {
		switch p.PID {
		case "0042", "0010", "0242", "0210":
			return []flashTry{tryMega}
		case "0043", "0001", "0243":
			return []flashTry{tryUno}
		}
	}
	return []flashTry{tryUno, tryNano, tryMega}
}

// Install loads the robot program onto the board on the current port.
func (r *Robot) Install() {
	r.mu.Lock()
	if r.st.State == "installing" || r.st.Port == "" {
		r.mu.Unlock()
		return
	}
	name := r.st.Port
	info := PortInfo{Name: name}
	for _, p := range r.st.Ports {
		if p.Name == name {
			info = p
		}
	}
	r.mu.Unlock()

	r.disconnect(-1, "")
	r.setState("installing", name, "Getting ready…")

	go func() {
		err := r.flash(info)
		if err != nil {
			log.Printf("install failed: %v", err)
			r.mu.Lock()
			r.failed[name] = true
			r.mu.Unlock()
			r.setState("failed", name, err.Error())
			return
		}
		log.Printf("install ok on %s", name)
		r.setState("checking", name, "")
		r.Rescan()
	}()
}

func (r *Robot) flash(p PortInfo) error {
	dir := filepath.Join(dataDir(), "tools")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "uno.hex"), unoHex, 0o644); err != nil {
		return fmt.Errorf("could not write to this computer's disk")
	}
	os.WriteFile(filepath.Join(dir, "mega.hex"), megaHex, 0o644)
	exe, conf, err := avrdudePath(dir)
	if err != nil {
		return err
	}
	time.Sleep(500 * time.Millisecond) // let the port settle after we closed it

	for _, t := range flashPlan(p) {
		r.setState("installing", p.Name, "Trying board type: "+t.label+"…")
		args := []string{}
		if conf != "" {
			args = append(args, "-C", conf)
		}
		args = append(args, "-p", t.chip, "-c", t.programmer, "-P", p.Name, "-b", t.baud, "-D",
			"-U", "flash:w:"+t.hex+":i")
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = dir // hex file is given by bare name so odd characters in the path cannot matter
		hideWindow(cmd)
		out, err := cmd.CombinedOutput()
		cancel()
		log.Printf("avrdude %s -> err=%v\n%s", strings.Join(args, " "), err, out)
		if err == nil {
			return nil
		}
		time.Sleep(800 * time.Millisecond)
	}
	return fmt.Errorf("the board did not accept the robot program")
}
