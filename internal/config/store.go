package config

import (
	"sync"
	"sync/atomic"
)

// Store holds the live config as snapshots that are never changed once
// published. A job reads one snapshot when it starts, so a setting changed
// meanwhile applies to the next job and a running job never sees half a
// change.
type Store struct {
	mu       sync.Mutex // serialises Update
	snapshot atomic.Pointer[Config]
}

// NewStore is a store whose first snapshot is cfg; the caller hands cfg
// over and does not change it afterwards.
func NewStore(cfg *Config) *Store {
	store := &Store{}
	store.snapshot.Store(cfg)
	return store
}

// Get is the current snapshot. Callers must not change it.
func (s *Store) Get() *Config { return s.snapshot.Load() }

// Update publishes a copy of the current snapshot that change has edited.
// change replaces slices and maps whole instead of editing them, since the
// copy shares them with the snapshot readers still hold.
func (s *Store) Update(change func(*Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.snapshot.Load()
	change(&next)
	s.snapshot.Store(&next)
}
