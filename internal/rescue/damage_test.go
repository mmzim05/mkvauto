package rescue

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// streamWithZeroUnits writes units of 6144 bytes; the listed ones are
// all zero, the rest hold data.
func streamWithZeroUnits(t *testing.T, units int, zero ...int) string {
	t.Helper()
	data := bytes.Repeat([]byte{0xC0}, units*UnitSize)
	for _, unit := range zero {
		clear(data[unit*UnitSize : (unit+1)*UnitSize])
	}
	path := filepath.Join(t.TempDir(), "00800.m2ts")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFindDamageGroupsNeighbouringZeroUnits(t *testing.T) {
	path := streamWithZeroUnits(t, 12, 3, 4, 9)
	got, err := FindDamage(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Range{{Start: 18432, End: 30720}, {Start: 55296, End: 61440}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("damage %v; want %v", got, want)
	}
}

func TestFindDamageOfACleanStreamIsEmpty(t *testing.T) {
	got, err := FindDamage(streamWithZeroUnits(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("damage %v; want none", got)
	}
}

func TestFindDamageSeesAHoleAtTheEnd(t *testing.T) {
	got, err := FindDamage(streamWithZeroUnits(t, 5, 4))
	if err != nil {
		t.Fatal(err)
	}
	want := Range{Start: 24576, End: 30720}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("damage %v; want [%v]", got, want)
	}
}
