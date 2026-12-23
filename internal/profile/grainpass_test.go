package profile

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const testSY = 100.0

func testTable(sy float64) string {
	return grainTableHeader + "\nE 0 " + grainTableEnd + " 1 1234 1\n\tp 3 7 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 " + g(sy) + " 255 " + g(sy) + "\n\tsCb 2 0 50 255 50\n\tsCr 2 0 50 255 50\n" +
		"\tcY 0 0\n\tcCb 0 0\n\tcCr 0 0\n"
}

// grainFake judges by the written table's luma strength: the wanted one is
// want times testSY; the loss is how far off the table is.
func grainFake(t *testing.T, want float64) GrainOptions {
	return GrainOptions{
		WorkDir: t.TempDir(),
		Encode:  func(_ context.Context, in, out string) error { return os.WriteFile(out, []byte("carrier"), 0o644) },
		Table:   func(context.Context, string, string) (string, error) { return testTable(testSY), nil },
		Apply: func(_ context.Context, in, out, table string) error {
			return os.WriteFile(out, []byte(table), 0o644)
		},
		Compare: func(_ context.Context, raw, decoded string) (grainDiff, error) {
			b, _ := os.ReadFile(decoded)
			var sy float64
			for _, l := range strings.Split(string(b), "\n") {
				if f := strings.Fields(l); len(f) > 4 && f[0] == "sY" {
					sy, _ = parseFloat(f[3])
				}
			}
			off := sy/testSY - want
			d := grainDiff{blocks: 10, source: 3, bands: make([]grainDiff, 3)}
			for i := range d.bands {
				d.bands[i] = grainDiff{blocks: 3, source: 1}
				if off > 0 {
					d.bands[i].excess = off
				} else {
					d.bands[i].deficit = -off
				}
			}
			d.excess, d.deficit = 3*math.Max(off, 0), 3*math.Max(-off, 0)
			return d, nil
		},
	}
}

func parseFloat(s string) (float64, error) { var v float64; _, err := fmt.Sscan(s, &v); return v, err }

func TestTuneSceneGrainFindsTheStrengthThatFitsTheClip(t *testing.T) {
	got, err := TuneSceneGrain(context.Background(), "raw", "den", grainFake(t, 0.8))
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Scale-0.8) > 0.12 {
		t.Fatalf("scale %v, want about 0.8: %+v", got.Scale, got)
	}
	if got.Table == "" || got.Reason == "" {
		t.Fatalf("%+v", got)
	}
}

// grainLevelFake keeps k/want of the source's grain at table strength k
// (the dark band less: it needs darkNeeds times more), with block noise
// that grows with the grain, so a loss that counts added grain twice is
// least at a weak strength, as on real clips (#123: 62-87% kept).
func grainLevelFake(t *testing.T, want, darkNeeds float64) GrainOptions {
	o := grainFake(t, want)
	o.Compare = func(_ context.Context, raw, decoded string) (grainDiff, error) {
		b, _ := os.ReadFile(decoded)
		var sy []float64
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Fields(l); len(f) > 4 && f[0] == "sY" {
				for i := 3; i < len(f); i += 2 {
					v, _ := parseFloat(f[i])
					sy = append(sy, v)
				}
			}
		}
		d := grainDiff{bands: make([]grainDiff, 3)}
		for i := range d.bands {
			s := sy[len(sy)-1] // testTable: the point at 0 is the dark band's, at 255 the others'
			if i == 0 {
				s = sy[0]
			}
			r := s / testSY / want
			if i == 0 {
				r /= darkNeeds
			}
			noise := 0.35 * r
			band := grainDiff{blocks: 10, source: 1, excess: noise + math.Max(0, r-1), deficit: noise + math.Max(0, 1-r)}
			d.bands[i] = band
			d.source, d.excess, d.deficit, d.blocks = d.source+band.source, d.excess+band.excess, d.deficit+band.deficit, d.blocks+band.blocks
		}
		return d, nil
	}
	return o
}

func TestTuneSceneGrainKeepsAllOfTheSourcesGrain(t *testing.T) {
	got, err := TuneSceneGrain(context.Background(), "raw", "den", grainLevelFake(t, 0.9, 1))
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Scale-0.9) > 0.03 {
		t.Fatalf("scale %v, want 0.9 (100%% of the grain kept): %s", got.Scale, got.Reason)
	}
	if math.Abs(got.Kept-1) > 0.03 {
		t.Fatalf("kept %v, want about 1: %s", got.Kept, got.Reason)
	}
}

func TestTheDarkBandGetsAllOfItsGrainToo(t *testing.T) {
	got, err := TuneSceneGrain(context.Background(), "raw", "den", grainLevelFake(t, 0.9, 1.4))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Bands) != 3 || got.Bands[0] < 1.3*got.Bands[1] {
		t.Fatalf("bands %v at x%.2f, want the dark band about x1.4 the others: %s", got.Bands, got.Scale, got.Reason)
	}
	if math.Abs(got.Kept-1) > 0.04 {
		t.Fatalf("shaped, the clip keeps %.0f%% of the grain, want about 100%%: %s", got.Kept*100, got.Reason)
	}
}

func TestCheckGrainMembersFailsAClipThatWantsAnotherStrength(t *testing.T) {
	opt := grainFake(t, 0.8)
	group := SceneGrain{Table: testTable(testSY), Scale: 0.8}
	failed, err := CheckGrainMembers(context.Background(), group, []GrainClip{{"r", "d"}}, 0, opt)
	if err != nil || len(failed) != 0 {
		t.Fatalf("a matching member failed: %v %v", failed, err)
	}
	opt = grainFake(t, 0.35) // the member wants far less grain than the group
	failed, err = CheckGrainMembers(context.Background(), group, []GrainClip{{"r", "d"}}, 0, opt)
	if err != nil || len(failed) != 1 {
		t.Fatalf("a member wanting x0.35 against x0.8 should fail: %v %v", failed, err)
	}
}

func TestSmoothScalesPullsAJumpDown(t *testing.T) {
	s := []float64{1, 1, 3, 1, 0.2}
	n := SmoothScales(s, 1.5)
	for i := 1; i < len(s); i++ {
		if s[i] > s[i-1]*1.5+1e-9 || s[i-1] > s[i]*1.5+1e-9 {
			t.Fatalf("still a jump at %d: %v", i, s)
		}
	}
	if n == 0 || s[2] >= 3 {
		t.Fatalf("%v %d", s, n)
	}
}

func TestASceneWithoutGrainDoesNotZeroItsNeighbours(t *testing.T) {
	// #132: one grainless scene pulled the whole film to strength 0.
	s := []float64{1.2, 1.4, 0, 1.05, 3, 0}
	SmoothScales(s, 1.5)
	want := []float64{1.2, 1.4, 0, 1.05, 1.575, 0}
	for i := range want {
		if math.Abs(s[i]-want[i]) > 1e-9 {
			t.Fatalf("got %v, want %v", s, want)
		}
	}
}

func TestAFilmWithGrainlessScenesKeepsGrainInEveryLaterScene(t *testing.T) {
	// #132: HA2's film table gave no scene any grain (smoothing pulled all to
	// 0), and after an apply_grain 0 entry the player showed no grain.
	scales := []float64{1.2, 0, 1.4, 1.05, 0, 0.9, 1.75}
	SmoothScales(scales, 0)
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

// MKVAUTO_TEST_CLIP (raw cut) with MKVAUTO_TEST_DENOISED (its denoised cut): the real thing, with
// lossless carriers, grav1synth on the PATH and an ffmpeg with libsvtav1.
func TestTuneSceneGrainOnARealClip(t *testing.T) {
	raw, den := os.Getenv("MKVAUTO_TEST_CLIP"), os.Getenv("MKVAUTO_TEST_DENOISED")
	if raw == "" || den == "" {
		t.Skip("MKVAUTO_TEST_CLIP and MKVAUTO_TEST_DENOISED not set")
	}
	if _, err := exec.LookPath("grav1synth"); err != nil {
		t.Skip("no grav1synth")
	}
	got, err := TuneSceneGrain(context.Background(), raw, den, GrainOptions{Lossless: true, WorkDir: t.TempDir(), Seconds: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scale %.2f loss %.3f bands %v: %s", got.Scale, got.Loss, got.Bands, got.Reason)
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
