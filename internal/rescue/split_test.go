package rescue

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// numberedStream writes a stream whose unit n holds the byte n+1, except
// the zero units.
func numberedStream(t *testing.T, units int, zero ...int) string {
	t.Helper()
	data := make([]byte, 0, units*UnitSize)
	for unit := 0; unit < units; unit++ {
		data = append(data, bytes.Repeat([]byte{byte(unit + 1)}, UnitSize)...)
	}
	for _, unit := range zero {
		clear(data[unit*UnitSize : (unit+1)*UnitSize])
	}
	path := filepath.Join(t.TempDir(), "00800.m2ts")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSplitCutsTheStreamAtTheDamage(t *testing.T) {
	path := numberedStream(t, 12, 3, 4, 9)
	damage := []Range{{Start: 3 * UnitSize, End: 5 * UnitSize},
		{Start: 9 * UnitSize, End: 10 * UnitSize}}
	parts, err := Split(path, damage, t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []Range{{Start: 0, End: 3 * UnitSize},
		{Start: 5 * UnitSize, End: 9 * UnitSize},
		{Start: 10 * UnitSize, End: 12 * UnitSize}}
	if len(parts.Segments) != len(want) {
		t.Fatalf("segments %v; want %v", parts.Segments, want)
	}
	source, _ := os.ReadFile(path)
	for i, segment := range parts.Segments {
		if segment.Range != want[i] {
			t.Fatalf("segment %d is %v; want %v", i, segment.Range, want[i])
		}
		got, err := os.ReadFile(segment.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, source[want[i].Start:want[i].End]) {
			t.Fatalf("segment %d holds the wrong bytes", i)
		}
	}
}

func TestSplitSkipsFragmentsThatAreTooSmall(t *testing.T) {
	path := numberedStream(t, 12, 3, 4, 9)
	damage := []Range{{Start: 3 * UnitSize, End: 5 * UnitSize},
		{Start: 9 * UnitSize, End: 10 * UnitSize}}
	parts, err := Split(path, damage, t.TempDir(), 3*UnitSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts.Segments) != 2 {
		t.Fatalf("segments %v; want the two of 3 and 4 units", parts.Segments)
	}
	skipped := Range{Start: 10 * UnitSize, End: 12 * UnitSize}
	if len(parts.Skipped) != 1 || parts.Skipped[0] != skipped {
		t.Fatalf("skipped %v; want [%v]", parts.Skipped, skipped)
	}
}

func TestSplitOfACleanStreamIsOneSegment(t *testing.T) {
	path := numberedStream(t, 4)
	parts, err := Split(path, nil, t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts.Segments) != 1 || parts.Segments[0].Range.Size() != 4*UnitSize {
		t.Fatalf("segments %v; want one of 4 units", parts.Segments)
	}
}
