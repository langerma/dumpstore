// Package scrub runs per-pool scrub schedules with dumpstore's own scheduler
// (#223). Schedules live in dumpstore's state directory; nothing is written
// to the OS's scrub configuration (/etc/default/zfs, periodic.conf). The OS
// mechanisms are only detected and shown — see os.go.
package scrub

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const fileName = "scrub-schedules.json"

// ErrNotFound: no schedule for that pool.
var ErrNotFound = errors.New("no scrub schedule for this pool")

// Schedule is one pool's scrub schedule and the outcome of its last run.
type Schedule struct {
	Pool string `json:"pool"`
	// Cron is the 5-field cron expression the scheduler fires on.
	Cron string `json:"schedule"`
	// DebianPropBefore is org.debian:periodic-scrub as dumpstore found it
	// before setting it to "disable" so Debian's monthly job doesn't scrub
	// the pool a second time; "-" means it was unset. Empty: dumpstore
	// didn't touch the property. Restored when the schedule is removed.
	DebianPropBefore string    `json:"debian_periodic_scrub_before,omitempty"`
	LastRun          time.Time `json:"last_run,omitzero"`
	// LastStatus is "started", "skipped" (a scrub was already running) or
	// "failed"; empty before the first run.
	LastStatus string `json:"last_status,omitempty"`
	LastError  string `json:"last_error,omitempty"`
}

// Store persists schedules as one JSON file, written atomically.
type Store struct {
	path      string
	mu        sync.Mutex
	schedules map[string]Schedule
}

// NewStore loads (or starts) the store in stateDir.
func NewStore(stateDir string) (*Store, error) {
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	s := &Store{path: filepath.Join(stateDir, fileName), schedules: map[string]Schedule{}}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.path, err)
	}
	var list []Schedule
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parse %s: %w", s.path, err)
	}
	for _, sc := range list {
		s.schedules[sc.Pool] = sc
	}
	return s, nil
}

// List returns all schedules, sorted by pool.
func (s *Store) List() []Schedule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *Store) listLocked() []Schedule {
	out := make([]Schedule, 0, len(s.schedules))
	for _, sc := range s.schedules {
		out = append(out, sc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pool < out[j].Pool })
	return out
}

// Get returns pool's schedule.
func (s *Store) Get(pool string) (Schedule, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.schedules[pool]
	return sc, ok
}

// Put creates or replaces pool's schedule. On a write error memory is left
// as it was.
func (s *Store) Put(sc Schedule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.schedules[sc.Pool]
	s.schedules[sc.Pool] = sc
	if err := s.saveLocked(); err != nil {
		if had {
			s.schedules[sc.Pool] = prev
		} else {
			delete(s.schedules, sc.Pool)
		}
		return err
	}
	return nil
}

// Delete removes pool's schedule and returns what it was.
func (s *Store) Delete(pool string) (Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.schedules[pool]
	if !ok {
		return Schedule{}, ErrNotFound
	}
	delete(s.schedules, pool)
	if err := s.saveLocked(); err != nil {
		s.schedules[pool] = sc
		return Schedule{}, err
	}
	return sc, nil
}

// RecordRun stores a run's outcome; a schedule removed meanwhile is left
// removed.
func (s *Store) RecordRun(pool string, at time.Time, status string, runErr error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.schedules[pool]
	if !ok {
		return nil
	}
	sc.LastRun, sc.LastStatus, sc.LastError = at.UTC(), status, ""
	if runErr != nil {
		sc.LastError = runErr.Error()
	}
	prev := s.schedules[pool]
	s.schedules[pool] = sc
	if err := s.saveLocked(); err != nil {
		s.schedules[pool] = prev
		return err
	}
	return nil
}

// saveLocked writes the file through a fresh temp file and rename, so a
// crash or a concurrent writer can't leave it half written (#274's lesson).
func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.listLocked(), "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), fileName+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o640)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, s.path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
