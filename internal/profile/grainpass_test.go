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
