package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Part is one moving part of the head. A and B are the two end-stop angles
// (A may be larger than B if the servo is mounted the other way round);
// Rest is where it sits when idle.
type Part struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	LabelA string  `json:"labelA"`
	LabelB string  `json:"labelB"`
	Fitted bool    `json:"fitted"`
	Pin    int     `json:"pin"`
	A      float64 `json:"a"`
	B      float64 `json:"b"`
	Rest   float64 `json:"rest"`
}

type Config struct {
	Board      string   `json:"board"`      // board the pins were last defaulted for
	PinsEdited bool     `json:"pinsEdited"` // user changed a pin: stop applying defaults
	SetupDone  bool     `json:"setupDone"`
	Speed      float64  `json:"speed"` // degrees per second for normal moves
	Voice      string   `json:"voice"`
	Phrases    []string `json:"phrases"`
	ManualPort string   `json:"manualPort"`
	Cameras    []string `json:"cameras"` // names of the cameras in the head; empty = guess
	CamChosen  bool     `json:"camChosen"`
	FlipX      bool     `json:"flipX"` // face following goes the wrong way sideways
	FlipY      bool     `json:"flipY"` // ... or up/down
	Parts      []Part   `json:"parts"`
}

// Standard InMoov head wiring on a Mega (MyRobotLab defaults) and a
// sensible layout for the smaller boards.
var defaultPins = map[string]map[string]int{
	"MEGA": {"jaw": 26, "eyex": 22, "eyey": 24, "neck": 12, "turn": 13},
	"UNO":  {"jaw": 3, "eyex": 5, "eyey": 6, "neck": 9, "turn": 10},
}

func defaultConfig() *Config {
	return &Config{
		Speed: 60,
		Phrases: []string{
			"Hello! I am awake.",
			"Nice to meet you.",
			"I am a robot. I was printed one layer at a time.",
			"Would you like a cup of tea?",
		},
		Parts: []Part{
			{ID: "turn", Name: "Head turn", LabelA: "Left", LabelB: "Right", Fitted: true, Pin: 13, A: 60, B: 120, Rest: 90},
			{ID: "neck", Name: "Head nod", LabelA: "Down", LabelB: "Up", Fitted: true, Pin: 12, A: 70, B: 110, Rest: 90},
			{ID: "eyex", Name: "Eyes left / right", LabelA: "Left", LabelB: "Right", Fitted: true, Pin: 22, A: 70, B: 100, Rest: 85},
			{ID: "eyey", Name: "Eyes up / down", LabelA: "Down", LabelB: "Up", Fitted: true, Pin: 24, A: 65, B: 95, Rest: 80},
			{ID: "jaw", Name: "Mouth", LabelA: "Closed", LabelB: "Open", Fitted: true, Pin: 26, A: 10, B: 25, Rest: 10},
		},
	}
}

var cfgMu sync.Mutex

func dataDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		d = os.TempDir()
	}
	d = filepath.Join(d, "RobotHead")
	os.MkdirAll(d, 0o755)
	return d
}

func cfgPath() string { return filepath.Join(dataDir(), "settings.json") }

func loadConfig() *Config {
	def := defaultConfig()
	b, err := os.ReadFile(cfgPath())
	if err != nil {
		return def
	}
	var c Config
	if json.Unmarshal(b, &c) != nil || len(c.Parts) != len(def.Parts) {
		return def
	}
	// names and labels always come from the program, not the file
	for i := range c.Parts {
		d := def.Parts[i]
		if c.Parts[i].ID != d.ID {
			return def
		}
		c.Parts[i].Name, c.Parts[i].LabelA, c.Parts[i].LabelB = d.Name, d.LabelA, d.LabelB
	}
	if c.Speed <= 0 {
		c.Speed = def.Speed
	}
	return &c
}

func saveConfig(c *Config) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp := cfgPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, cfgPath())
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
