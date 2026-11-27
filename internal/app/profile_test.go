package app

import (
	"sync/atomic"
	"testing"
)

func TestAnalyzeSlotsBoundConcurrency(t *testing.T) {
	if cap(analyzeSlots) != 2 {
		t.Fatalf("analyze slots = %d, want 2", cap(analyzeSlots))
	}
	var running, peak atomic.Int32
	done := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func() {
			analyzeSlots <- struct{}{}
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			running.Add(-1)
			<-analyzeSlots
			done <- struct{}{}
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}
	if peak.Load() > 2 {
		t.Fatalf("%d inspections ran at once, want at most 2", peak.Load())
	}
}
