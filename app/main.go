package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

//go:embed web
var webFS embed.FS

const addr = "127.0.0.1:8642"

func main() {
	url := "http://" + addr + "/"
	noBrowser := os.Getenv("ROBOTHEAD_NOBROWSER") != ""

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// already running: just bring up its window
		if !noBrowser {
			openBrowser(url)
		}
		return
	}

	if f, err := os.OpenFile(filepath.Join(dataDir(), "log.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
		if noBrowser {
			log.SetOutput(io.MultiWriter(f, os.Stderr))
		} else {
			log.SetOutput(f)
		}
	}

	cfg := loadConfig()
	if p := os.Getenv("ROBOTHEAD_PORT"); p != "" {
		cfg.ManualPort = p
	}
	robot := NewRobot(cfg)
	go robot.ScanLoop()

	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	post := func(path string, h func(body map[string]any)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, q *http.Request) {
			if q.Method != http.MethodPost || !sameOrigin(q) {
				http.Error(w, "no", http.StatusForbidden)
				return
			}
			body := map[string]any{}
			json.NewDecoder(io.LimitReader(q.Body, 1<<20)).Decode(&body)
			h(body)
			w.Write([]byte("{}"))
		})
	}
	num := func(b map[string]any, k string) float64 { f, _ := b[k].(float64); return f }
	str := func(b map[string]any, k string) string { s, _ := b[k].(string); return s }

	mux.HandleFunc("/api/state", func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"status": robot.Snapshot(), "config": robot.Config(), "log": filepath.Join(dataDir(), "log.txt")})
	})

	mux.HandleFunc("/api/events", func(w http.ResponseWriter, q *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		ch := robot.Subscribe()
		defer robot.Unsubscribe(ch)
		write := func(s Status) {
			b, _ := json.Marshal(s)
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
		write(robot.Snapshot())
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-q.Context().Done():
				return
			case s := <-ch:
				write(s)
			case <-tick.C:
				write(robot.Snapshot())
			}
		}
	})

	post("/api/move", func(b map[string]any) { robot.Move(str(b, "id"), num(b, "pos")) })
	post("/api/jaw", func(b map[string]any) { robot.Jaw(num(b, "pos")) })
	post("/api/raw", func(b map[string]any) { robot.Raw(str(b, "id"), num(b, "angle")) })
	post("/api/wake", func(b map[string]any) { robot.Wake() })
	post("/api/relax", func(b map[string]any) { robot.Relax() })
	post("/api/action", func(b map[string]any) { robot.Action(str(b, "name")) })
	post("/api/alive", func(b map[string]any) { on, _ := b["on"].(bool); robot.Alive(on) })
	post("/api/follow", func(b map[string]any) { on, _ := b["on"].(bool); robot.Follow(on) })
	post("/api/track", func(b map[string]any) { robot.Track(num(b, "x"), num(b, "y")) })
	post("/api/install", func(b map[string]any) { robot.Install() })
	post("/api/rescan", func(b map[string]any) { robot.Rescan() })
	post("/api/parts", func(b map[string]any) {
		raw, _ := json.Marshal(b["parts"])
		var parts []Part
		if json.Unmarshal(raw, &parts) == nil {
			done, _ := b["setupDone"].(bool)
			robot.UpdateParts(parts, done)
		}
	})
	post("/api/prefs", func(b map[string]any) {
		robot.UpdatePrefs(func(c *Config) {
			if v, ok := b["voice"].(string); ok {
				c.Voice = v
			}
			if v, ok := b["speed"].(float64); ok {
				c.Speed = clamp(v, 10, 300)
			}
			if v, ok := b["manualPort"].(string); ok {
				c.ManualPort = v
			}
			if v, ok := b["flipX"].(bool); ok {
				c.FlipX = v
			}
			if v, ok := b["flipY"].(bool); ok {
				c.FlipY = v
			}
			if v, ok := b["cameras"].([]any); ok {
				c.Cameras, c.CamChosen = nil, true
				for _, p := range v {
					if s, ok := p.(string); ok && len(c.Cameras) < 2 {
						c.Cameras = append(c.Cameras, s)
					}
				}
			}
			if v, ok := b["phrases"].([]any); ok {
				c.Phrases = nil
				for _, p := range v {
					if s, ok := p.(string); ok && s != "" && len(c.Phrases) < 40 {
						c.Phrases = append(c.Phrases, s)
					}
				}
			}
		})
		if _, ok := b["manualPort"]; ok {
			robot.Rescan()
		}
	})

	// Close the program when its window has been closed.
	go func() {
		seen := false
		idle := time.Now()
		for range time.Tick(time.Second) {
			if robot.Subscribers() > 0 {
				seen, idle = true, time.Now()
				continue
			}
			limit := 5 * time.Minute
			if seen {
				limit = 12 * time.Second
			}
			if time.Since(idle) > limit {
				log.Printf("window closed, shutting down")
				robot.Relax()
				time.Sleep(200 * time.Millisecond)
				os.Exit(0)
			}
		}
	}()

	if !noBrowser {
		go func() { time.Sleep(300 * time.Millisecond); openBrowser(url) }()
	}
	log.Fatal(http.Serve(ln, mux))
}

// sameOrigin stops other web pages from driving the robot.
func sameOrigin(q *http.Request) bool {
	o := q.Header.Get("Origin")
	return o == "" || o == "http://"+addr
}
