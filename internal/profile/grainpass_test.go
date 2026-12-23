package profile

import (
	"strings"
	"testing"
)

const testSY = 100.0

func testTable(sy float64) string {
	return grainTableHeader + "\nE 0 " + grainTableEnd + " 1 1234 1\n\tp 3 7 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 " + g(sy) + " 255 " + g(sy) + "\n\tsCb 2 0 50 255 50\n\tsCr 2 0 50 255 50\n" +
		"\tcY 0 0\n\tcCb 0 0\n\tcCr 0 0\n"
}

func TestAFilmWithGrainlessScenesKeepsGrainInEveryLaterScene(t *testing.T) {
	// #132: HA2's film table gave no scene any grain (all were pulled to 0), and after an apply_grain 0 entry the player showed no grain.
	scales := []float64{1.2, 0, 1.4, 1.05, 0, 0.9, 1.75}
	var scenes []SceneTable
	for i, s := range scales {
		tbl := ""
		if s > 0 {
			tbl = testTable(60)
		}
		scenes = append(scenes, SceneTable{Start: float64(i * 10), Table: tbl, Scale: s})
	}
	film, err := JoinGrainTables(scenes)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range scenes {
		got, err := grainStrengthAt(film, s.Start+5)
		if err != nil {
			t.Fatal(err)
		}
		if (got > 0) != (s.Table != "") {
			t.Errorf("scene %d (table %v) has strength %v in the film:\n%s", i, s.Table != "", got, film)
		}
	}
	if !strings.Contains(film, " 1 1234 1\n") || strings.Contains(film, " 0 1234 1\n") {
		t.Errorf("every entry must apply (a grainless scene at strength 0):\n%s", film)
	}
}

func TestGrainStrengthAtReadsTheEntryOfThatTime(t *testing.T) {
	film := grainTableHeader + "\nE 0 100000000 1 7 1\n\tp 0\n\tsY 2 0 40 255 20\n" +
		"E 100000000 200000000 0 7 1\n\tp 0\n\tsY 1 0 50\n" +
		"E 200000000 " + grainTableEnd + " 1 7 1\n\tp 0\n\tsY 1 0 0\n"
	for _, c := range []struct{ at, want float64 }{{0, 30}, {9.99, 30}, {10, 0}, {15, 0}, {20, 0}, {9999, 0}} {
		if got, err := grainStrengthAt(film, c.at); err != nil || got != c.want {
			t.Errorf("at %v: %v %v, want %v", c.at, got, err, c.want)
		}
	}
}

func TestJoinGrainTablesRunsEachSceneFromItsStart(t *testing.T) {
	joined, err := JoinGrainTables([]SceneTable{
		{Start: 0, Table: testTable(100), Scale: 1},
		{Start: 12.5, Table: testTable(60), Scale: 0.5},
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseGrainTable(joined)
	if err != nil || len(entries) != 2 {
		t.Fatalf("%d entries: %v\n%s", len(entries), err, joined)
	}
	if !strings.Contains(joined, "E 125000000 ") || !strings.Contains(joined, "sY 2 0 30 255 30") {
		t.Errorf("second scene should start at 12.5 s with strength 30:\n%s", joined)
	}
}

func TestAFilmSceneWithoutGrainBecomesAnEntryOfStrengthZero(t *testing.T) {
	// Not apply_grain 0: after such an entry the film showed no grain at
	// all in HA2 (#132), so it applies at strength 0.
	tbl := grainTableHeader + "\nE 0 " + grainTableEnd + " 1 7391 1\n\tp 0 6 0 8 0 0 128 192 256 0 0 0\n\tsY 1 0 40\n"
	out, err := JoinGrainTables([]SceneTable{{Start: 0, Table: tbl, Scale: 1}, {Start: 10, Table: "", Scale: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "E 100000000 "+grainTableEnd+" 1 7391 1\n\tp 0 6 0 8 0 0 128 192 256 0 0 0\n\tsY 1 0 0\n") {
		t.Errorf("the grainless scene must apply at strength 0:\n%s", out)
	}
	if none, err := JoinGrainTables([]SceneTable{{Start: 0}, {Start: 5}}); err != nil || none != "" {
		t.Errorf("a film without any grain gets no table: %q %v", none, err)
	}
}
