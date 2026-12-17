package config

import (
	"sync"
	"testing"
)

func TestAReaderKeepsTheSnapshotItTookWhileSettingsChange(t *testing.T) {
	store := NewStore(&Config{RawDir: "/a"})
	before := store.Get()
	store.Update(func(c *Config) { c.RawDir = "/b" })
	if before.RawDir != "/a" {
		t.Errorf("the earlier snapshot changed to %q", before.RawDir)
	}
	if got := store.Get().RawDir; got != "/b" {
		t.Errorf("current %q; want /b", got)
	}
}

func TestUpdatesFromManyGoroutinesAreAllKept(t *testing.T) {
	store := NewStore(&Config{})
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store.Update(func(c *Config) { c.HandBrake.Threads++ })
			_ = store.Get().HandBrake.Threads
		}()
	}
	wg.Wait()
	if got := store.Get().HandBrake.Threads; got != 100 {
		t.Fatalf("threads %d; want 100 updates kept", got)
	}
}
