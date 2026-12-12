package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Memory is the short list of things the robot remembers between days.
type Memory struct {
	mu    sync.Mutex
	Facts []string `json:"facts"`
}

const maxFacts = 40

func memPath() string { return filepath.Join(dataDir(), "memory.json") }

func loadMemory() *Memory {
	m := &Memory{}
	if b, err := os.ReadFile(memPath()); err == nil {
		json.Unmarshal(b, m)
	}
	return m
}

func (m *Memory) save() {
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := memPath() + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, memPath())
	}
}

func (m *Memory) List() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.Facts...)
}

func (m *Memory) Add(fact string) {
	fact = strings.TrimSpace(strings.ReplaceAll(fact, "\n", " "))
	if fact == "" {
		return
	}
	if len(fact) > 200 {
		fact = fact[:200]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.Facts {
		if strings.EqualFold(f, fact) {
			return
		}
	}
	m.Facts = append(m.Facts, fact)
	if len(m.Facts) > maxFacts {
		m.Facts = m.Facts[len(m.Facts)-maxFacts:] // oldest drop off
	}
	m.save()
}

func (m *Memory) Forget(i int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i < 0 || i >= len(m.Facts) {
		return
	}
	m.Facts = append(m.Facts[:i], m.Facts[i+1:]...)
	m.save()
}
