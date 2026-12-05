package profile

import (
	"strings"
	"testing"
)

const oneEntryTable = "filmgrn1\nE 0 9223372036854775807 1 7391 1\n\tp 3 7 0 11 0 1 128 192 256 128 192 256\n\tsY 3 0 20 128 20 255 20\n"

func TestSceneScale(t *testing.T) {
	s := sceneGrain{levels: []float64{4, 4, 0, 8, 8, 8, 8, 8, 2, 2, 2, 2, 2}, typical: 4}
	cases := []struct {
		at, want float64
	}{
		{0, 1},    // 4, 4, (none), 8: median of 4, 4, 8
		{12, 2},   // the 8 stretch
		{22, 0.5}, // the 2 stretch
	}
	for _, c := range cases {
		if got := s.scale(c.at); got != c.want {
			t.Errorf("scale(%v) = %v, want %v", c.at, got, c.want)
		}
	}
	if got := (sceneGrain{}).scale(10); got != 1 {
		t.Errorf("unscanned scale = %v, want 1", got)
	}
}

func TestTimedGrainTable(t *testing.T) {
	table, err := timedGrainTable(oneEntryTable,
		[]GrainScene{{0, 1}, {10, 0.5}, {20, 0}})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseGrainTable(table)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("%d entries, want 3:\n%s", len(entries), table)
	}
	for index, want := range []float64{20, 10, 1} {
		if entries[index].strength != want {
			t.Errorf("entry %d strength %v, want %v", index, entries[index].strength, want)
		}
	}
	for _, want := range []string{"E 0 100000000 1 7391 1", "E 100000000 200000000 1 7391 1",
		"E 200000000 9223372036854775807 0 7391 1"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}
}

func TestShapeGrainTable(t *testing.T) {
	// Bands' middles in 8 bits: 62.5, 137.5, 205.
	shaped := shapeGrainTable(oneEntryTable, []float64{1, 0.5, 0.5})
	if !strings.Contains(shaped, "sY 3 0 20 128 11 255 10") {
		t.Errorf("shaped table:\n%s", shaped)
	}
}
