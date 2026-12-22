package profile

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// feat makes a sample whose histogram sits in one bin (brightness 16*bin).
func feat(bin int, motion float64) sampleFeat {
	var s sampleFeat
	s.hist[bin] = 1
	s.mean = float64(bin*16 + 8)
	s.motion = motion
	if bin < 4 {
		s.dark = 1
	} else if bin < 12 {
		s.mid = 1
	} else {
		s.bright = 1
	}
	return s
}

// shotFilm builds samples from (bin, seconds) runs.
func shotFilm(runs ...[2]int) []sampleFeat {
	var f []sampleFeat
	for _, r := range runs {
		for i := 0; i < r[1]*passFPS; i++ {
			f = append(f, feat(r[0], 1))
		}
	}
	return f
}

func TestCutsAreFoundWhereTheBrightnessJumps(t *testing.T) {
	f := shotFilm([2]int{2, 10}, [2]int{12, 10}, [2]int{6, 10})
	cuts := detectCuts(f)
	want := []int{10 * passFPS, 20 * passFPS}
	if len(cuts) != 2 || cuts[0] != want[0] || cuts[1] != want[1] {
		t.Fatalf("cuts %v, want %v", cuts, want)
	}
}

func TestEveryScenePassRuleHoldsOnAFilm(t *testing.T) {
	// two looks alternating, with a 2 s shot (too short to stand alone)
	f := shotFilm([2]int{2, 12}, [2]int{12, 9}, [2]int{2, 10}, [2]int{3, 1}, [2]int{12, 11}, [2]int{2, 6})
	dur := float64(len(f)) / passFPS
	pass, err := buildPass(f, dur, nil)
	if err != nil {
		t.Fatal(err)
	}
	at := 0.0
	for _, s := range pass.Scenes {
		if math.Abs(s.Start-at) > 1e-9 {
			t.Fatalf("scene %d starts at %v, the one before ended at %v", s.ID, s.Start, at)
		}
		if s.End-s.Start < passMinScene {
			t.Errorf("scene %d is %.1f s, under the minimum", s.ID, s.End-s.Start)
		}
		if s.ClipAt < s.Start || s.ClipAt+passClip > s.End+1e-9 {
			t.Errorf("scene %d clip at %v is outside %v..%v", s.ID, s.ClipAt, s.Start, s.End)
		}
		at = s.End
	}
	if math.Abs(at-dur) > 1e-9 {
		t.Fatalf("scenes end at %v, film at %v", at, dur)
	}
	for _, g := range pass.Groups {
		if len(g.Scenes) == 0 {
			t.Errorf("group %d has no scenes", g.ID)
		}
	}
	if len(pass.Groups) != 2 {
		t.Errorf("%d groups, want the 2 looks: %+v", len(pass.Groups), pass.Scenes)
	}
}

func TestAShortShotJoinsTheNeighbourItLooksMostLike(t *testing.T) {
	// the 2 s shot is bright like the scene after it, not the one before
	f := shotFilm([2]int{2, 10}, [2]int{12, 2}, [2]int{13, 10})
	pass, err := buildPass(f, float64(len(f))/passFPS, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pass.Scenes) != 2 || pass.Scenes[0].End != 10 {
		t.Fatalf("scenes %+v", pass.Scenes)
	}
}

func TestMemberCheckCanKeepASceneOutOfAGroup(t *testing.T) {
	f := shotFilm([2]int{2, 10}, [2]int{12, 10}, [2]int{2, 10})
	dur := float64(len(f)) / passFPS
	plain, _ := buildPass(f, dur, nil)
	refused, _ := buildPass(f, dur, func(PassGroup, PassScene, PassScene) bool { return false })
	if len(plain.Groups) != 2 || len(refused.Groups) != 3 {
		t.Fatalf("groups plain %d, refused %d", len(plain.Groups), len(refused.Groups))
	}
}

func TestAFilmShorterThanOneSceneIsOneScene(t *testing.T) {
	pass, err := buildPass(shotFilm([2]int{3, 2}), 2, nil)
	if err != nil || len(pass.Scenes) != 1 || pass.Scenes[0].End != 2 {
		t.Fatalf("%+v %v", pass, err)
	}
}

func TestFingerprintDistanceIsZeroForTheSameAndSymmetric(t *testing.T) {
	a := fingerprintOf(shotFilm([2]int{2, 5}), 0, 40)
	b := fingerprintOf(shotFilm([2]int{12, 5}), 0, 40)
	if a.Distance(a) != 0 || a.Distance(b) != b.Distance(a) || a.Distance(b) < 0.5 {
		t.Fatalf("distances %v %v", a.Distance(a), a.Distance(b))
	}
}

func TestPassScenesCutsAFilmIntoClipsAndFiles(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	film := filepath.Join(dir, "film.mkv")
	// 6 s dark, 6 s bright, 6 s dark again: three scenes, two groups.
	out, err := exec.Command("ffmpeg", "-v", "error", "-y",
		"-f", "lavfi", "-i", "color=c=0x202020:s=320x180:r=24:d=6",
		"-f", "lavfi", "-i", "color=c=0xe0e0e0:s=320x180:r=24:d=6",
		"-f", "lavfi", "-i", "color=c=0x202020:s=320x180:r=24:d=6",
		"-filter_complex", "[0][1][2]concat=n=3:v=1:a=0", "-c:v", "libx264", film).CombinedOutput()
	if err != nil {
		t.Skipf("cannot make the test film: %v %s", err, out)
	}
	work := filepath.Join(dir, "pass")
	pass, err := PassScenes(context.Background(), film, work, ScenePassOptions{MinFree: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(pass.Scenes) != 3 || len(pass.Groups) != 2 {
		t.Fatalf("scenes %d groups %d: %+v", len(pass.Scenes), len(pass.Groups), pass.Scenes)
	}
	for _, s := range pass.Scenes {
		if _, err := os.Stat(filepath.Join(work, s.Clip)); err != nil {
			t.Errorf("scene %d: %v", s.ID, err)
		}
	}
	for _, name := range []string{"scenes.json", "groups.json"} {
		if _, err := os.Stat(filepath.Join(work, name)); err != nil {
			t.Error(err)
		}
	}
	// the guard: an impossible free-space limit stops the cut, loudly
	_, err = PassScenes(context.Background(), film, filepath.Join(dir, "guard"),
		ScenePassOptions{MinFree: math.MaxUint64})
	if err == nil || !strings.Contains(err.Error(), "guard") {
		t.Errorf("free-space guard: %v", err)
	}
}

func TestSubsetKeepsOnlyTheGroupsAndTheirScenes(t *testing.T) {
	p := &ScenePass{Duration: 30,
		Groups: []PassGroup{{ID: 1, Scenes: []int{1, 3}}, {ID: 2, Scenes: []int{2}}, {ID: 3, Scenes: []int{4}}},
		Scenes: []PassScene{{ID: 1, Group: 1}, {ID: 2, Group: 2}, {ID: 3, Group: 1}, {ID: 4, Group: 3}}}
	s := p.subset([]int{1, 3})
	if len(s.Groups) != 2 || len(s.Scenes) != 3 || s.Scenes[1].ID != 3 || len(p.Groups) != 3 {
		t.Errorf("%+v (original %+v)", s, p)
	}
}
