package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type RecordState struct {
	FQDN       string    `json:"fqdn"`
	CurrentIP  string    `json:"current_ip"`  // what DreamHost DNS points to
	Changes    int       `json:"changes"`     // number of times we updated/created it
	LastChange time.Time `json:"last_change"` // when we last updated it
	LastCheck  time.Time `json:"last_check"`
	Status     string    `json:"status"` // "ok", "updated", "created", "error"
	Error      string    `json:"error,omitempty"`
}

type persisted struct {
	PublicIP  string                  `json:"public_ip"`
	LastRun   time.Time               `json:"last_run"`
	LastError string                  `json:"last_error,omitempty"`
	Records   map[string]*RecordState `json:"records"`
}

type State struct {
	mu      sync.Mutex
	path    string
	data    persisted
	NextRun time.Time
}

func LoadState(path string) (*State, error) {
	s := &State{path: path, data: persisted{Records: map[string]*RecordState{}}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return s, err
	}
	if s.data.Records == nil {
		s.data.Records = map[string]*RecordState{}
	}
	return s, nil
}

// Update runs fn with the lock held, then saves to disk.
func (s *State) Update(fn func(p *persisted)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.data)
	return s.saveLocked()
}

func (s *State) saveLocked() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

type Snapshot struct {
	PublicIP  string
	LastRun   time.Time
	NextRun   time.Time
	LastError string
	Records   []RecordState
}

// Snapshot returns a copy for display, limited to the configured records
// (in config order) so removed records don't linger on the page.
func (s *State) Snapshot(order []string) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := Snapshot{
		PublicIP:  s.data.PublicIP,
		LastRun:   s.data.LastRun,
		NextRun:   s.NextRun,
		LastError: s.data.LastError,
	}
	for _, fqdn := range order {
		if r, ok := s.data.Records[fqdn]; ok {
			snap.Records = append(snap.Records, *r)
		} else {
			snap.Records = append(snap.Records, RecordState{FQDN: fqdn, Status: "pending"})
		}
	}
	if order == nil {
		for _, r := range s.data.Records {
			snap.Records = append(snap.Records, *r)
		}
		sort.Slice(snap.Records, func(i, j int) bool { return snap.Records[i].FQDN < snap.Records[j].FQDN })
	}
	return snap
}

func (s *State) SetNextRun(t time.Time) {
	s.mu.Lock()
	s.NextRun = t
	s.mu.Unlock()
}
