package app

import "testing"

func TestSystemStatsReadsThisMachine(t *testing.T) {
	a := &App{}
	a.GetSystemStats()
	stats := a.GetSystemStats()
	if stats.Cores == 0 || stats.MemTotal == 0 || stats.MemUsed > stats.MemTotal {
		t.Fatalf("stats = %+v; want cores and memory", stats)
	}
	if stats.CPU < 0 || stats.CPU > 100 {
		t.Fatalf("cpu = %.1f%%", stats.CPU)
	}
}
