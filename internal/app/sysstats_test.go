package app

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestSensorReadsLabelledAndUnlabelledInputs(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("temp1_input", "41850")
	write("temp1_label", "Composite")
	write("temp1_crit", "84850")
	write("temp2_input", "61850")
	write("temp2_label", "Sensor 1")
	got, ok := sensor(dir, "SSD", "Composite")
	if !ok || got.C != 41.85 || got.Hot != 84.85 {
		t.Fatalf("sensor = %+v, %v; want 41.85 C, hot at 84.85", got, ok)
	}
	if _, ok := sensor(dir, "RAM", ""); ok {
		t.Fatal("a labelled temp1 read as an unlabelled one")
	}
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "temp1_input"), []byte("43000"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok = sensor(plain, "RAM", "")
	if !ok || got.C != 43 || got.Hot != hotTemp {
		t.Fatalf("unlabelled sensor = %+v, %v", got, ok)
	}
}
