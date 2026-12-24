package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fakeDeps(denoiseFails ...int) TuneDeps {
	return TuneDeps{
		Scenes: func(_ context.Context, dir string) (*ScenePass, error) {
			p := &ScenePass{Duration: 500}
			for i := 1; i <= 5; i++ {
				p.Scenes = append(p.Scenes, PassScene{ID: i, Start: float64(i-1) * 100, End: float64(i) * 100,
					Group: map[int]int{1: 1, 2: 1, 3: 1, 4: 2, 5: 2}[i], Clip: filepath.Join("clips", "scene-"+string(rune('0'+i))+".mkv")})
			}
			p.Groups = []PassGroup{{ID: 1, Scenes: []int{1, 2, 3}}, {ID: 2, Scenes: []int{4, 5}}}
			return p, nil
		},
		Denoise: func(context.Context, string) (DenoiseChoice, error) {
			return DenoiseChoice{Denoiser: "nlmeans", Setting: 2, Strength: 44,
				Series: []DenoiseSeries{{Denoiser: "nlmeans", Points: []DenoisePoint{{0.2, 0.98}, {0.44, 0.9}}}}}, nil
		},
		Members: func(_ context.Context, _ DenoiseChoice, clips []string) ([]int, error) {
			return denoiseFails, nil
		},
		Apply: func(_ context.Context, _ DenoiseChoice, in, out string) error {
			return os.WriteFile(out, []byte("x"), 0o644)
		},
		Sweep: func(_ context.Context, group int, _ []string) (GroupSweep, error) {
			return syntheticSweep(group, 1+0.2*float64(group)), nil
		},
		Record: func(_ context.Context, sc PassScene, _ DenoiseChoice) (GrainRecord, error) {
			return GrainRecord{Pieces: []GrainPiece{{First: sc.ID, Frames: 10}}}, nil
		},
		Grain: func(_ context.Context, _ PassScene, _ DenoiseChoice, _ GrainRecord, _ int) (SceneGrain, error) {
			return SceneGrain{Table: testTable(100), Scale: 1}, nil
		},
	}
}

func TestRunTuningRunsAllPhasesPlansPresetsAndSavesTheResult(t *testing.T) {
	dir := t.TempDir()
	deps := fakeDeps(0) // the first member of group 1 (scene 2) fails the denoise check
	var asked atomic.Int32
	deps.Ask = func(_ context.Context, plans []PresetPlan) (string, error) { asked.Add(1); return "saver", nil }
	var steps []string
	deps.Progress = func(s string) {
		if !strings.Contains(s, " group ") && !strings.HasPrefix(s, "Grain of") { // the progress lines inside a step
			steps = append(steps, s)
		}
	}
	res, err := RunTuning(context.Background(), dir, TuneSettings{Title: "Fake Film", ReportDir: filepath.Join(dir, "reports")}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Load() != 1 || res.Chosen != "saver" || len(res.Plans) != 3 {
		t.Fatalf("asked %d, chosen %q, plans %d", asked.Load(), res.Chosen, len(res.Plans))
	}
	groups := map[int]bool{}
	for _, d := range res.Decisions {
		groups[d.Group] = true
	}
	if len(groups) != 4 { // groups 1, 2 and one split-off scene from each (the fake fails the first member of each) 2
		t.Fatalf("groups %v, want each failed member alone", groups)
	}
	if res.Decisions[1].Group == 1 || !strings.Contains(strings.Join(res.Notes, "\n"), "scene 2 left group 1") {
		t.Errorf("scene 2 should have left group 1: %+v notes %v", res.Decisions[1], res.Notes)
	}
	if _, err := parseGrainTable(res.FilmGrain); err != nil {
		t.Errorf("film grain table: %v", err)
	}
	for _, f := range []string{"tuning.json", "reports/Tuning report.pdf", "ckpt-*/denoised/scene-0001.mkv"} {
		if m, err := filepath.Glob(filepath.Join(dir, f)); err != nil || len(m) != 1 {
			t.Errorf("%s: %v %v", f, m, err)
		}
	}
	var saved TuningResult
	b, _ := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err := json.Unmarshal(b, &saved); err != nil || saved.Chosen != "saver" || len(saved.Decisions) != 5 {
		t.Errorf("saved result: %v %+v", err, saved.Chosen)
	}
	if strings.Join(steps, ",") != "Scenes,Groups,Presets,Grain,Report" {
		t.Errorf("steps %v", steps)
	}
}

func TestAFixedPresetNeverAsksAndAskWithNobodyToAskIsAnError(t *testing.T) {
	deps := fakeDeps()
	deps.Ask = func(context.Context, []PresetPlan) (string, error) { t.Fatal("asked"); return "", nil }
	res, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "quality"}, deps)
	if err != nil || res.Chosen != "quality" {
		t.Fatalf("%v %v", res, err)
	}
	deps.Ask = nil
	if _, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{}, deps); err == nil ||
		!strings.Contains(err.Error(), "nothing can ask") {
		t.Errorf("want a plain error, got %v", err)
	}
}

// Phase 4 gets each scene's own record from phase 2 and the CRF of the
// balanced plan, whichever preset the film is encoded with.
func TestTheGrainOfEachSceneIsMeasuredAtTheBalancedPresetsCRF(t *testing.T) {
	deps := fakeDeps()
	var mu sync.Mutex
	crf := map[int]int{}
	deps.Grain = func(_ context.Context, sc PassScene, _ DenoiseChoice, rec GrainRecord, at int) (SceneGrain, error) {
		mu.Lock()
		defer mu.Unlock()
		crf[sc.ID] = at
		if rec.Pieces[0].First != sc.ID {
			t.Errorf("scene %d got the record of scene %d", sc.ID, rec.Pieces[0].First)
		}
		return SceneGrain{Table: testTable(100), Scale: 1}, nil
	}
	res, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "saver", Jobs: 3}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if len(crf) != 5 {
		t.Errorf("grain of %d scenes, want all 5", len(crf))
	}
	for _, s := range res.Plans[1].Scenes { // quality, balanced, saver
		if crf[s.Scene] != s.CRF {
			t.Errorf("scene %d sampled at CRF %d, the balanced plan has %d", s.Scene, crf[s.Scene], s.CRF)
		}
	}
}

func TestAFailingPhaseStopsTheRunAndSaysWhich(t *testing.T) {
	deps := fakeDeps()
	deps.Grain = func(context.Context, PassScene, DenoiseChoice, GrainRecord, int) (SceneGrain, error) {
		return SceneGrain{}, os.ErrInvalid
	}
	_, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced"}, deps)
	if err == nil || !strings.Contains(err.Error(), "grain of scene") {
		t.Fatalf("%v", err)
	}
}

// MKVAUTO_TEST_FILM: a short film (a minute or less) to take through the
// whole real run: scene pass, denoise, sweeps, grain, preset, final encode and
// check. Needs ffmpeg with libvmaf and libsvtav1, SvtAv1EncApp, grav1synth and
// MKVAUTO_TEST_PYTHON (opencv, numpy) on the PATH. It is slow.
func TestTuningRunEndToEndOnARealFilm(t *testing.T) {
	film := os.Getenv("MKVAUTO_TEST_FILM")
	if film == "" {
		t.Skip("MKVAUTO_TEST_FILM not set")
	}
	ctx := context.Background()
	dir := t.TempDir()
	if keep := os.Getenv("MKVAUTO_TEST_KEEP"); keep != "" {
		dir = keep
	}
	a, err := probe(ctx, film)
	if err != nil {
		t.Fatal(err)
	}
	cnt, err := run(ctx, 10*time.Minute, "ffprobe", "-v", "error", "-count_frames", "-select_streams", "v:0",
		"-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", film)
	if err != nil {
		t.Fatal(err)
	}
	frames, _ := strconv.Atoi(strings.TrimSpace(string(cnt)))
	deps := NewTuneDeps(RealOptions{Src: film,
		Meter:     PythonMeter{Python: os.Getenv("MKVAUTO_TEST_PYTHON")},
		Denoise:   DenoiseOptions{StepShare: 0.25, FineSteps: 2},
		Denoisers: []Denoiser{DefaultDenoisers[0], FFTDenoiser}, // hqdn3d and fftdnoiz: nlmeans is too slow for a test
		CRFs:      []float64{24, 32, 40},
		Progress:  func(s string) { t.Log("step:", s) }})
	res, err := RunTuning(ctx, dir, TuneSettings{Preset: "balanced", Title: "End to end", ReportDir: filepath.Join(dir, "reports"), SweepClips: 1}, deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scenes %d, chosen %s, report %s", len(res.Scenes), res.Chosen, res.ReportPath)
	for _, pl := range res.Plans {
		t.Logf("%s: %s, %s %s", pl.Name, bytesText(pl.EstBytes), hoursMinutes(pl.EstTime), pl.Warning)
	}
	out := filepath.Join(dir, "final.mkv")
	fr, err := RunFinal(ctx, film, dir, out, a.FPS, frames, res, []Denoiser{DefaultDenoisers[0], FFTDenoiser},
		FinalDeps{Parallel: 2, CheckSpots: []float64{2, a.Duration / 2}, Encode: SvtAv1App("", 8, nil)})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(out)
	t.Logf("final %s, source %s", bytesText(float64(st.Size())), func() string { s, _ := os.Stat(film); return bytesText(float64(s.Size())) }())
	for _, c := range fr.Checks {
		t.Logf("check at %.0f s: %v grain ratio %.2f loss %.2f detail loss %.3f", c.At, c.Scores, c.GrainRatio, c.GrainLoss, c.DetailLoss)
	}
}

func TestAMetricNobodyScoredIsOneWarningNotOneNotePerGroupAndPreset(t *testing.T) {
	deps := fakeDeps()
	deps.Sweep = func(_ context.Context, group int, _ []string) (GroupSweep, error) {
		sw := syntheticSweep(group, 1)
		for i := range sw.Points {
			delete(sw.Points[i].Scores, "xpsnr")
		}
		return sw, nil
	}
	res, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced"}, deps)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, note := range res.Notes {
		if strings.Contains(note, "xpsnr") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d notes name xpsnr: %v", n, res.Notes)
	}
}

// A group is swept while another is still being denoised, and the result does
// not depend on which group finishes first.
func TestGroupsGoFromDenoiseToSweepOnTheirOwnAndKeepTheirOrder(t *testing.T) {
	set := TuneSettings{Preset: "balanced", Jobs: 2}
	want, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced"}, fakeDeps(0))
	if err != nil {
		t.Fatal(err)
	}
	deps := fakeDeps(0)
	swept := make(chan struct{})
	var once sync.Once
	dn, sw := deps.Denoise, deps.Sweep
	deps.Denoise = func(ctx context.Context, clip string) (DenoiseChoice, error) {
		if strings.HasSuffix(clip, "scene-1.mkv") { // group 1 waits for group 2's sweep
			select {
			case <-swept:
			case <-time.After(10 * time.Second):
				t.Error("no group was swept while group 1 was being denoised")
			}
		}
		return dn(ctx, clip)
	}
	deps.Sweep = func(ctx context.Context, group int, clips []string) (GroupSweep, error) {
		once.Do(func() { close(swept) })
		return sw(ctx, group, clips)
	}
	got, err := RunTuning(context.Background(), t.TempDir(), set, deps)
	if err != nil {
		t.Fatal(err)
	}
	got.Made = want.Made
	a, _ := json.Marshal(want)
	b, _ := json.Marshal(got)
	if string(a) != string(b) {
		t.Errorf("the result depends on the order the groups finish in:\n%s\n%s", a, b)
	}
}

func TestARestartRedoesNoFinishedUnitAndAChangedStampRedoesAll(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	counting := func(stamp string) TuneDeps {
		d := fakeDeps()
		d.Stamp = stamp
		d.Ask = func(context.Context, []PresetPlan) (string, error) { return "saver", nil }
		dn, sw, gr, ap, rc := d.Denoise, d.Sweep, d.Grain, d.Apply, d.Record
		d.Denoise = func(c context.Context, s string) (DenoiseChoice, error) { calls.Add(1); return dn(c, s) }
		d.Sweep = func(c context.Context, g int, s []string) (GroupSweep, error) { calls.Add(1); return sw(c, g, s) }
		d.Record = func(c context.Context, s PassScene, ch DenoiseChoice) (GrainRecord, error) {
			calls.Add(1)
			return rc(c, s, ch)
		}
		d.Grain = func(c context.Context, s PassScene, ch DenoiseChoice, r GrainRecord, crf int) (SceneGrain, error) {
			calls.Add(1)
			return gr(c, s, ch, r, crf)
		}
		d.Apply = func(c context.Context, ch DenoiseChoice, in, out string) error {
			calls.Add(1)
			return ap(c, ch, in, out)
		}
		return d
	}
	set := TuneSettings{Title: "Fake Film", Jobs: 2}
	first, err := RunTuning(context.Background(), dir, set, counting("a"))
	if err != nil {
		t.Fatal(err)
	}
	made := calls.Swap(0)
	if made == 0 {
		t.Fatal("the first run did nothing")
	}
	again, err := RunTuning(context.Background(), dir, set, counting("a"))
	if err != nil {
		t.Fatal(err)
	}
	if n := calls.Swap(0); n != 0 {
		t.Errorf("a restart redid %d finished units", n)
	}
	if again.Chosen != first.Chosen || len(again.Decisions) != len(first.Decisions) {
		t.Errorf("the restart gave another result: %v vs %v", again.Chosen, first.Chosen)
	}
	if _, err := RunTuning(context.Background(), dir, set, counting("b")); err != nil {
		t.Fatal(err)
	}
	if n := calls.Swap(0); n != made {
		t.Errorf("a changed stamp redid %d units, want all %d", n, made)
	}
}

func TestFailedMembersAreRegroupedBySearchingTheFirstAndCheckingTheRest(t *testing.T) {
	// clips a..e failed their group. a's own choice holds for b and c only (d and e need less),
	// d's choice holds for e: three groups instead of five.
	searched := []string{}
	deps := TuneDeps{
		Denoise: func(_ context.Context, clip string) (DenoiseChoice, error) {
			searched = append(searched, clip)
			return DenoiseChoice{Denoiser: "hqdn3d", Setting: float64(len(searched))}, nil
		},
		Members: func(_ context.Context, ch DenoiseChoice, clips []string) ([]int, error) {
			var bad []int
			for i, c := range clips {
				if (ch.Setting == 1 && (c == "d" || c == "e")) || false {
					bad = append(bad, i)
				}
			}
			return bad, nil
		},
	}
	out, err := regroupFailed(context.Background(), []int{0, 1, 2, 3, 4}, []string{"a", "b", "c", "d", "e"}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Leader != 0 || len(out[0].Members) != 2 || out[1].Leader != 3 || len(out[1].Members) != 1 {
		t.Errorf("%+v", out)
	}
	if strings.Join(searched, "") != "ad" {
		t.Errorf("searched %v: one search per group", searched)
	}
}

func TestAFailedMemberNoDenoiserPaysForIsAloneAndTheRestGoOn(t *testing.T) {
	n := 0
	deps := TuneDeps{
		Denoise: func(_ context.Context, clip string) (DenoiseChoice, error) {
			n++
			if clip == "a" {
				return DenoiseChoice{}, nil
			}
			return DenoiseChoice{Denoiser: "hqdn3d", Setting: 3}, nil
		},
		Members: func(context.Context, DenoiseChoice, []string) ([]int, error) { return nil, nil },
	}
	out, err := regroupFailed(context.Background(), []int{0, 1, 2}, []string{"a", "b", "c"}, deps)
	if err != nil || len(out) != 2 || out[0].Choice.Denoiser != "" || len(out[0].Members) != 0 || len(out[1].Members) != 1 {
		t.Errorf("%+v %v", out, err)
	}
}

func TestARegroupedGroupNeverTakesTheIDOfAnotherGroupOfASubset(t *testing.T) {
	// groups 1, 2 and 3; the subset tunes 1 and 3. Each loses its first
	// member: the two new groups must not be called 3 (len+1 once was).
	deps := fakeDeps(0)
	deps.Scenes = func(_ context.Context, dir string) (*ScenePass, error) {
		p := &ScenePass{Duration: 600}
		for i := 1; i <= 6; i++ {
			p.Scenes = append(p.Scenes, PassScene{ID: i, Start: float64(i-1) * 100, End: float64(i) * 100,
				Group: (i + 1) / 2, Clip: filepath.Join("clips", "scene-"+strconv.Itoa(i)+".mkv")})
		}
		p.Groups = []PassGroup{{ID: 1, Scenes: []int{1, 2}}, {ID: 2, Scenes: []int{3, 4}}, {ID: 3, Scenes: []int{5, 6}}}
		return p, nil
	}
	res, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced", Only: []int{1, 3}}, deps)
	if err != nil {
		t.Fatal(err)
	}
	of := map[int]int{}
	for _, d := range res.Decisions {
		of[d.Scene] = d.Group
	}
	if len(of) != 4 || of[1] == of[2] || of[5] == of[6] || of[2] == of[5] || of[2] == of[6] || of[6] == of[1] {
		t.Errorf("scenes to groups %v: four groups, none shared", of)
	}
}

func TestRetuneGrainRedoesOnlyTheGrainOfAFinishedTuning(t *testing.T) {
	dir := t.TempDir()
	first, err := RunTuning(context.Background(), dir, TuneSettings{Preset: "balanced"}, fakeDeps())
	if err != nil {
		t.Fatal(err)
	}
	old, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "grain-scene-*.json"))
	if len(old) != 5 {
		t.Fatalf("grain files %v, want one per scene", old)
	}
	for _, f := range old {
		os.Remove(f)
	}
	deps := TuneDeps{Record: fakeDeps().Record, // the denoise and the sweeps would panic
		Grain: func(context.Context, PassScene, DenoiseChoice, GrainRecord, int) (SceneGrain, error) {
			return SceneGrain{Table: testTable(40), Scale: 1}, nil
		}}
	if _, err := RetuneGrain(context.Background(), dir, 2, deps); err != nil {
		t.Fatal(err)
	}
	saved, err := LoadTuning(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saved.FilmGrain, "sY 2 0 40 255 40") || saved.Chosen != first.Chosen || len(saved.Sweeps) != len(first.Sweeps) {
		t.Errorf("saved %s:\n%s", saved.Chosen, saved.FilmGrain)
	}
}
