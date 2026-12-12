package main

import (
	"bytes"
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
	"go.bug.st/serial/enumerator"
)

type PortInfo struct {
	Name  string `json:"name"`
	Desc  string `json:"desc"`
	VID   string `json:"vid"`
	PID   string `json:"pid"`
	Known bool   `json:"known"` // looks like an Arduino-type USB adapter
}

// States the screen understands:
//
//	searching  nothing plugged in
//	checking   talking to a board to see if it is the robot
//	nobrain    a board is plugged in but has no robot program on it
//	installing loading the robot program onto the board
//	failed     install did not work
//	busy       the port is in use by another program
//	connected  all good
type Status struct {
	State   string             `json:"state"`
	Port    string             `json:"port"`
	Board   string             `json:"board"`
	Message string             `json:"message"`
	Awake   bool               `json:"awake"`
	Alive   bool               `json:"alive"`
	Follow  bool               `json:"follow"`
	Ports   []PortInfo         `json:"ports"`
	Pos     map[string]float64 `json:"pos"`
}

type Robot struct {
	mu       sync.Mutex
	cfg      *Config
	st       Status
	port     serial.Port
	connGen  int
	attached []bool
	pos      map[string]float64
	failed   map[string]bool // ports that did not answer as a robot
	actGen   int
	subs     map[chan Status]bool
	kick     chan struct{}

	wmu sync.Mutex // serialises writes to the port
}

var knownVIDs = map[string]bool{"2341": true, "2A03": true, "1A86": true, "0403": true, "10C4": true, "067B": true}

func NewRobot(cfg *Config) *Robot {
	r := &Robot{
		cfg:      cfg,
		attached: make([]bool, len(cfg.Parts)),
		pos:      map[string]float64{},
		failed:   map[string]bool{},
		subs:     map[chan Status]bool{},
		kick:     make(chan struct{}, 1),
	}
	r.st.State = "searching"
	for _, p := range cfg.Parts {
		r.pos[p.ID] = restP(p)
	}
	return r
}

func restP(p Part) float64 {
	if p.A == p.B {
		return 0.5
	}
	return clamp((p.Rest-p.A)/(p.B-p.A), 0, 1)
}

// ---------- status plumbing ----------

func (r *Robot) snapshotLocked() Status {
	s := r.st
	s.Pos = map[string]float64{}
	for k, v := range r.pos {
		s.Pos[k] = v
	}
	s.Ports = append([]PortInfo(nil), r.st.Ports...)
	return s
}

func (r *Robot) Snapshot() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked()
}

func (r *Robot) notifyLocked() {
	s := r.snapshotLocked()
	for ch := range r.subs {
		select {
		case ch <- s:
		default:
		}
	}
}

func (r *Robot) Subscribe() chan Status {
	ch := make(chan Status, 8)
	r.mu.Lock()
	r.subs[ch] = true
	r.mu.Unlock()
	return ch
}

func (r *Robot) Unsubscribe(ch chan Status) {
	r.mu.Lock()
	delete(r.subs, ch)
	r.mu.Unlock()
}

func (r *Robot) Subscribers() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subs)
}

func (r *Robot) setState(state, port, msg string) {
	r.mu.Lock()
	if r.st.State != state || r.st.Port != port || r.st.Message != msg {
		r.st.State, r.st.Port, r.st.Message = state, port, msg
		r.notifyLocked()
	}
	r.mu.Unlock()
}

// ---------- finding the robot ----------

func (r *Robot) listPorts() []PortInfo {
	var out []PortInfo
	seen := map[string]bool{}
	if list, err := enumerator.GetDetailedPortsList(); err == nil {
		for _, p := range list {
			if !p.IsUSB {
				continue // skip Bluetooth and built-in ports: they hang or are never the robot
			}
			vid := strings.ToUpper(p.VID)
			desc := p.Product
			if desc == "" {
				desc = "USB device"
			}
			out = append(out, PortInfo{Name: p.Name, Desc: desc, VID: vid, PID: strings.ToUpper(p.PID), Known: knownVIDs[vid]})
			seen[p.Name] = true
		}
	}
	r.mu.Lock()
	manual := r.cfg.ManualPort
	r.mu.Unlock()
	if manual != "" && !seen[manual] {
		out = append(out, PortInfo{Name: manual, Desc: "chosen by hand", Known: true})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Name == manual) != (out[j].Name == manual) {
			return out[i].Name == manual
		}
		return out[i].Known && !out[j].Known
	})
	return out
}

// Rescan forgets what we learnt about each port and looks again.
func (r *Robot) Rescan() {
	r.mu.Lock()
	r.failed = map[string]bool{}
	r.mu.Unlock()
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

func (r *Robot) ScanLoop() {
	for {
		r.scanOnce()
		select {
		case <-r.kick:
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func (r *Robot) scanOnce() {
	ports := r.listPorts()

	r.mu.Lock()
	r.st.Ports = ports
	state := r.st.State
	cur := r.st.Port
	present := map[string]bool{}
	for _, p := range ports {
		present[p.Name] = true
	}
	for name := range r.failed {
		if !present[name] {
			delete(r.failed, name) // unplugged: check it afresh next time
		}
	}
	r.mu.Unlock()

	switch state {
	case "installing":
		return
	case "connected":
		if !present[cur] {
			r.disconnect(-1, "The robot was unplugged.")
		}
		return
	}

	if len(ports) == 0 {
		r.setState("searching", "", "")
		return
	}

	busy := ""
	candidate := ""
	for _, p := range ports {
		r.mu.Lock()
		skip := r.failed[p.Name]
		r.mu.Unlock()
		if skip {
			if candidate == "" {
				candidate = p.Name
			}
			continue
		}
		r.setState("checking", p.Name, "")
		sp, board, err := probe(p.Name)
		if err == nil {
			r.connected(sp, p.Name, board)
			return
		}
		log.Printf("probe %s: %v", p.Name, err)
		if isBusy(err) {
			busy = p.Name
			continue // do not remember: it may be freed any moment
		}
		if isGone(err) {
			continue // a hand-picked port that is not plugged in
		}
		if candidate == "" {
			candidate = p.Name
		}
		r.mu.Lock()
		r.failed[p.Name] = true
		r.mu.Unlock()
	}

	if busy != "" {
		r.setState("busy", busy, "")
		return
	}
	if candidate == "" {
		r.setState("searching", "", "")
		return
	}
	r.mu.Lock()
	keepFailed := r.st.State == "failed"
	r.mu.Unlock()
	if !keepFailed {
		r.setState("nobrain", candidate, "")
	}
}

func isGone(err error) bool {
	if pe, ok := err.(*serial.PortError); ok {
		return pe.Code() == serial.PortNotFound
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such file")
}

func isBusy(err error) bool {
	if pe, ok := err.(*serial.PortError); ok {
		return pe.Code() == serial.PortBusy || pe.Code() == serial.PermissionDenied
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "busy") || strings.Contains(s, "denied")
}

// probe opens a port (which restarts an Arduino) and waits for the robot
// program to introduce itself.
func probe(name string) (serial.Port, string, error) {
	sp, err := serial.Open(name, &serial.Mode{BaudRate: 115200})
	if err != nil {
		return nil, "", err
	}
	sp.SetReadTimeout(200 * time.Millisecond)
	start := time.Now()
	lastAsk := start
	var acc []byte
	buf := make([]byte, 256)
	for time.Since(start) < 4500*time.Millisecond {
		n, err := sp.Read(buf)
		if err != nil {
			sp.Close()
			return nil, "", err
		}
		acc = append(acc, buf[:n]...)
		if i := bytes.Index(acc, []byte("INMOOV-HEAD")); i >= 0 {
			if j := bytes.IndexByte(acc[i:], '\n'); j >= 0 {
				f := strings.Fields(string(acc[i : i+j]))
				board := "UNO"
				if len(f) >= 3 {
					board = f[2]
				}
				return sp, board, nil
			}
		}
		if len(acc) > 4096 {
			acc = acc[len(acc)-256:]
		}
		// the board needs ~1.5 s to boot before it can hear us
		if time.Since(start) > 1500*time.Millisecond && time.Since(lastAsk) > 500*time.Millisecond {
			sp.Write([]byte("?\n"))
			lastAsk = time.Now()
		}
	}
	sp.Close()
	return nil, "", fmt.Errorf("no robot program answered")
}

func (r *Robot) connected(sp serial.Port, name, board string) {
	r.mu.Lock()
	r.port = sp
	r.connGen++
	gen := r.connGen
	for i := range r.attached {
		r.attached[i] = false
	}
	// first time on this kind of board: use the standard wiring for it
	if r.cfg.Board != board {
		if pins, ok := defaultPins[board]; ok && !r.cfg.PinsEdited {
			for i := range r.cfg.Parts {
				r.cfg.Parts[i].Pin = pins[r.cfg.Parts[i].ID]
			}
		}
		r.cfg.Board = board
		go saveConfig(r.cfgCopyLocked())
	}
	r.st.State, r.st.Port, r.st.Board, r.st.Message = "connected", name, board, ""
	r.st.Awake, r.st.Alive, r.st.Follow = false, false, false
	r.notifyLocked()
	r.mu.Unlock()
	log.Printf("connected on %s (%s)", name, board)
	go r.reader(sp, gen)
}

func (r *Robot) reader(sp serial.Port, gen int) {
	sp.SetReadTimeout(500 * time.Millisecond)
	buf := make([]byte, 256)
	for {
		_, err := sp.Read(buf)
		r.mu.Lock()
		stale := r.connGen != gen || r.port == nil
		r.mu.Unlock()
		if stale {
			return
		}
		if err != nil {
			log.Printf("read: %v", err)
			r.disconnect(gen, "The robot was unplugged.")
			return
		}
	}
}

// disconnect drops the connection. gen < 0 means "whatever is current".
func (r *Robot) disconnect(gen int, msg string) {
	r.mu.Lock()
	if r.port == nil || (gen >= 0 && gen != r.connGen) {
		r.mu.Unlock()
		return
	}
	sp := r.port
	r.port = nil
	r.connGen++
	r.actGen++
	r.st.State, r.st.Port, r.st.Message = "searching", "", msg
	r.st.Awake, r.st.Alive, r.st.Follow = false, false, false
	r.notifyLocked()
	r.mu.Unlock()
	sp.Close()
	log.Printf("disconnected: %s", msg)
}

func (r *Robot) send(line string) bool {
	r.mu.Lock()
	sp, gen := r.port, r.connGen
	r.mu.Unlock()
	if sp == nil {
		return false
	}
	r.wmu.Lock()
	_, err := sp.Write([]byte(line + "\n"))
	r.wmu.Unlock()
	if err != nil {
		log.Printf("write: %v", err)
		r.disconnect(gen, "The robot was unplugged.")
		return false
	}
	return true
}

// ---------- config ----------

func (r *Robot) cfgCopyLocked() *Config {
	c := *r.cfg
	c.Parts = append([]Part(nil), r.cfg.Parts...)
	c.Phrases = append([]string(nil), r.cfg.Phrases...)
	return &c
}

func (r *Robot) Config() *Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfgCopyLocked()
}

// UpdateParts takes the Set-up screen's values for every part.
func (r *Robot) UpdateParts(parts []Part, setupDone bool) {
	r.mu.Lock()
	var detach []int
	for i := range r.cfg.Parts {
		for _, n := range parts {
			if n.ID != r.cfg.Parts[i].ID {
				continue
			}
			p := &r.cfg.Parts[i]
			if n.Pin != p.Pin && n.Pin >= 2 && n.Pin <= 53 {
				p.Pin = n.Pin
				r.cfg.PinsEdited = true
				detach = append(detach, i)
			}
			if n.Fitted != p.Fitted {
				p.Fitted = n.Fitted
				detach = append(detach, i)
			}
			p.A, p.B, p.Rest = clamp(n.A, 0, 180), clamp(n.B, 0, 180), clamp(n.Rest, 0, 180)
			lo, hi := p.A, p.B
			if lo > hi {
				lo, hi = hi, lo
			}
			p.Rest = clamp(p.Rest, lo, hi)
			r.pos[p.ID] = restP(*p)
		}
	}
	if setupDone {
		r.cfg.SetupDone = true
	}
	for _, i := range detach {
		r.attached[i] = false
	}
	c := r.cfgCopyLocked()
	r.notifyLocked()
	r.mu.Unlock()
	for _, i := range detach {
		r.send(fmt.Sprintf("D %d", i))
	}
	saveConfig(c)
}

func (r *Robot) UpdatePrefs(f func(c *Config)) {
	r.mu.Lock()
	f(r.cfg)
	c := r.cfgCopyLocked()
	r.mu.Unlock()
	saveConfig(c)
}

// ---------- movement ----------

func speedFactor(id string) float64 {
	switch id {
	case "jaw":
		return 0 // mouth snaps
	case "eyex", "eyey":
		return 3 // eyes dart
	}
	return 1
}

func (r *Robot) cancelActions() {
	r.mu.Lock()
	r.actGen++
	if r.st.Alive || r.st.Follow {
		r.st.Alive, r.st.Follow = false, false
		r.notifyLocked()
	}
	r.mu.Unlock()
}

// setAngle drives one part to an absolute angle, attaching it if needed.
func (r *Robot) setAngle(idx int, angle, speed float64) {
	r.mu.Lock()
	p := r.cfg.Parts[idx]
	att := r.attached[idx]
	r.attached[idx] = true
	r.mu.Unlock()
	angle = clamp(angle, 0, 180)
	if !att {
		r.send(fmt.Sprintf("A %d %d %.1f", idx, p.Pin, angle))
		return
	}
	r.send(fmt.Sprintf("M %d %.1f %.0f", idx, angle, speed))
}

func (r *Robot) index(id string) int {
	for i, p := range r.cfg.Parts {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// moveP moves a part to a position between its two end stops (0..1).
// Ignored while the robot is asleep.
func (r *Robot) moveP(id string, pos float64, slow float64) {
	r.mu.Lock()
	idx := r.index(id)
	if idx < 0 || !r.st.Awake || !r.cfg.Parts[idx].Fitted {
		r.mu.Unlock()
		return
	}
	p := r.cfg.Parts[idx]
	pos = clamp(pos, 0, 1)
	r.pos[id] = pos
	speed := r.cfg.Speed * speedFactor(id) * slow
	r.mu.Unlock()
	r.setAngle(idx, p.A+(p.B-p.A)*pos, speed)
}

// Move is a slider being dragged by the user.
func (r *Robot) Move(id string, pos float64) {
	r.cancelActions()
	r.moveP(id, pos, 1)
}

// Jaw is used by speech; it must not interrupt whatever else is going on.
func (r *Robot) Jaw(pos float64) { r.moveP("jaw", pos, 1) }

// Raw is the Set-up screen moving a part to an exact angle, limits ignored.
func (r *Robot) Raw(id string, angle float64) {
	r.cancelActions()
	r.mu.Lock()
	idx := r.index(id)
	r.mu.Unlock()
	if idx < 0 {
		return
	}
	r.setAngle(idx, angle, 45)
}

func (r *Robot) Wake() {
	r.cancelActions()
	r.mu.Lock()
	if r.st.State != "connected" {
		r.mu.Unlock()
		return
	}
	parts := append([]Part(nil), r.cfg.Parts...)
	att := append([]bool(nil), r.attached...)
	for i, p := range parts {
		r.attached[i] = p.Fitted
		r.pos[p.ID] = restP(p)
	}
	r.st.Awake = true
	r.notifyLocked()
	r.mu.Unlock()
	for i, p := range parts {
		if !p.Fitted {
			continue
		}
		if att[i] {
			r.send(fmt.Sprintf("M %d %.1f 45", i, p.Rest))
		} else {
			r.send(fmt.Sprintf("A %d %d %.1f", i, p.Pin, p.Rest))
		}
		time.Sleep(150 * time.Millisecond) // stagger so the servos do not all draw current at once
	}
}

func (r *Robot) Relax() {
	r.cancelActions()
	r.mu.Lock()
	for i := range r.attached {
		r.attached[i] = false
	}
	r.st.Awake, r.st.Follow = false, false
	r.notifyLocked()
	r.mu.Unlock()
	r.send("X")
}

// ---------- canned moves ----------

type step struct {
	id   string
	off  float64 // offset from the rest position, in end-stop-to-end-stop units
	wait time.Duration
}

var actions = map[string][]step{
	"centre": {{"turn", 0, 0}, {"neck", 0, 0}, {"eyex", 0, 0}, {"eyey", 0, 0}, {"jaw", 0, 300 * time.Millisecond}},
	"yes": {{"neck", 0.4, 450 * time.Millisecond}, {"neck", -0.4, 450 * time.Millisecond},
		{"neck", 0.4, 450 * time.Millisecond}, {"neck", -0.4, 450 * time.Millisecond}, {"neck", 0, 300 * time.Millisecond}},
	"no": {{"turn", -0.3, 500 * time.Millisecond}, {"turn", 0.3, 700 * time.Millisecond},
		{"turn", -0.3, 700 * time.Millisecond}, {"turn", 0.3, 700 * time.Millisecond}, {"turn", 0, 400 * time.Millisecond}},
	"look": {{"eyex", -0.5, 400 * time.Millisecond}, {"turn", -0.5, 1800 * time.Millisecond},
		{"eyex", 0.5, 400 * time.Millisecond}, {"turn", 0.5, 2600 * time.Millisecond},
		{"eyex", 0, 200 * time.Millisecond}, {"turn", 0, 1200 * time.Millisecond}},
	"surprise": {{"jaw", 1, 0}, {"eyey", 0.5, 0}, {"neck", 0.3, 1500 * time.Millisecond},
		{"jaw", 0, 0}, {"eyey", 0, 0}, {"neck", 0, 300 * time.Millisecond}},
}

func (r *Robot) offset(id string, off float64) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := r.index(id)
	if i < 0 {
		return 0.5
	}
	return clamp(restP(r.cfg.Parts[i])+off, 0, 1)
}

func (r *Robot) stillRunning(gen int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.actGen == gen && r.st.Awake && r.st.State == "connected"
}

func (r *Robot) Action(name string) {
	steps, ok := actions[name]
	if !ok {
		return
	}
	r.cancelActions()
	r.mu.Lock()
	gen := r.actGen
	r.mu.Unlock()
	go func() {
		for _, s := range steps {
			if !r.stillRunning(gen) {
				return
			}
			r.moveP(s.id, r.offset(s.id, s.off), 1)
			time.Sleep(s.wait)
		}
		r.mu.Lock()
		r.notifyLocked() // let the sliders catch up
		r.mu.Unlock()
	}()
}

// Alive makes small random movements so the head does not look switched off.
func (r *Robot) Alive(on bool) {
	r.cancelActions()
	if !on {
		return
	}
	r.mu.Lock()
	if !r.st.Awake {
		r.mu.Unlock()
		return
	}
	gen := r.actGen
	r.st.Alive = true
	r.notifyLocked()
	r.mu.Unlock()
	go func() {
		for {
			time.Sleep(time.Duration(1200+rand.Intn(3000)) * time.Millisecond)
			if !r.stillRunning(gen) {
				return
			}
			switch rand.Intn(5) {
			case 0, 1: // glance
				r.moveP("eyex", r.offset("eyex", rand.Float64()*0.8-0.4), 1)
				r.moveP("eyey", r.offset("eyey", rand.Float64()*0.4-0.2), 1)
			case 2: // turn towards something, slowly
				off := rand.Float64()*0.6 - 0.3
				r.moveP("turn", r.offset("turn", off), 0.5)
				r.moveP("eyex", r.offset("eyex", off), 1)
			case 3:
				r.moveP("neck", r.offset("neck", rand.Float64()*0.4-0.2), 0.5)
			case 4: // back to looking straight ahead
				r.moveP("eyex", r.offset("eyex", 0), 1)
				r.moveP("eyey", r.offset("eyey", 0), 1)
				r.moveP("turn", r.offset("turn", 0), 0.5)
			}
		}
	}()
}

// ---------- following a face seen by the eye cameras ----------

// Follow switches face following on or off. The screen does the seeing and
// reports where the face is with Track.
func (r *Robot) Follow(on bool) {
	r.cancelActions()
	if !on {
		return
	}
	r.mu.Lock()
	if r.st.Awake && r.st.State == "connected" {
		r.st.Follow = true
		r.notifyLocked()
	}
	r.mu.Unlock()
}

// Track is told how far the face is from the middle of the picture:
// ex -1 (far left) .. +1 (far right), ey -1 (top) .. +1 (bottom).
// The cameras sit in the eyes, so the eyes steer until the face is centred
// and the head then turns to bring the eyes back to straight ahead.
func (r *Robot) Track(ex, ey float64) {
	r.mu.Lock()
	if !r.st.Follow || !r.st.Awake {
		r.mu.Unlock()
		return
	}
	if r.cfg.FlipX {
		ex = -ex
	}
	if r.cfg.FlipY {
		ey = -ey
	}
	fitted := map[string]bool{}
	rest := map[string]float64{}
	pos := map[string]float64{}
	for _, p := range r.cfg.Parts {
		fitted[p.ID] = p.Fitted
		rest[p.ID] = restP(p)
		pos[p.ID] = r.pos[p.ID]
	}
	r.mu.Unlock()

	ex, ey = clamp(ex, -1, 1), clamp(ey, -1, 1)
	const dead = 0.08
	axis := func(eye, head string, err float64) {
		if fitted[eye] {
			if err > dead || err < -dead {
				pos[eye] = clamp(pos[eye]+0.3*err, 0, 1)
				r.moveP(eye, pos[eye], 1)
			}
			// head chases the eyes
			off := pos[eye] - rest[eye]
			if fitted[head] && (off > 0.12 || off < -0.12) {
				r.moveP(head, pos[head]+0.07*off, 1)
			}
			return
		}
		if fitted[head] && (err > dead || err < -dead) {
			r.moveP(head, pos[head]+0.08*err, 1)
		}
	}
	axis("eyex", "turn", ex)
	axis("eyey", "neck", -ey) // lower in the picture means look down
}

// Gesture plays a canned move on top of whatever the head is doing (for
// example following a face) without switching that off. Offsets are taken
// from where each part is now, so the head ends up where it started.
func (r *Robot) Gesture(name string) {
	steps, ok := actions[name]
	if !ok {
		return
	}
	r.mu.Lock()
	base := map[string]float64{}
	for k, v := range r.pos {
		base[k] = v
	}
	gen := r.connGen
	r.mu.Unlock()
	go func() {
		for _, s := range steps {
			r.mu.Lock()
			ok := r.connGen == gen && r.st.Awake
			r.mu.Unlock()
			if !ok {
				return
			}
			r.moveP(s.id, clamp(base[s.id]+s.off, 0, 1), 1)
			time.Sleep(s.wait)
		}
	}()
}
