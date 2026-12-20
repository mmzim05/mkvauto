package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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
		Grain: func(context.Context, string, string) (SceneGrain, error) {
			return SceneGrain{Table: testTable(100), Scale: 0.8}, nil
		},
		GrainMembers: func(context.Context, SceneGrain, []GrainClip) ([]int, error) { return nil, nil },
	}
}

func TestRunTuningRunsAllPhasesPlansPresetsAndSavesTheResult(t *testing.T) {
	dir := t.TempDir()
	deps := fakeDeps(0) // the first member of group 1 (scene 2) fails the denoise check
	var asked atomic.Int32
	deps.Ask = func(_ context.Context, plans []PresetPlan) (string, error) { asked.Add(1); return "saver", nil }
	var steps []string
	deps.Progress = func(s string) { steps = append(steps, s) }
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
	for _, f := range []string{"tuning.json", "reports/Tuning report.pdf", "denoised/scene-0001.mkv"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	var saved TuningResult
	b, _ := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err := json.Unmarshal(b, &saved); err != nil || saved.Chosen != "saver" || len(saved.Decisions) != 5 {
		t.Errorf("saved result: %v %+v", err, saved.Chosen)
	}
	if strings.Join(steps, ",") != "Scenes,Denoise,Encoder sweeps,Grain,Presets,Report" {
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

func TestParallelGrainAndSweepsGiveTheSameResultAsOneAfterTheOther(t *testing.T) {
	a, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced"}, fakeDeps())
	if err != nil {
		t.Fatal(err)
	}
	b, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced", ParallelWithEncoder: true}, fakeDeps())
	if err != nil {
		t.Fatal(err)
	}
	if a.FilmGrain != b.FilmGrain || len(a.Plans) != len(b.Plans) || a.Plans[1].EstBytes != b.Plans[1].EstBytes {
		t.Fatal("parallel mode changed the result")
	}
}

func TestAFailingPhaseStopsTheRunAndSaysWhich(t *testing.T) {
	deps := fakeDeps()
	deps.Grain = func(context.Context, string, string) (SceneGrain, error) { return SceneGrain{}, os.ErrInvalid }
	_, err := RunTuning(context.Background(), t.TempDir(), TuneSettings{Preset: "balanced", ParallelWithEncoder: true}, deps)
	if err == nil || !strings.Contains(err.Error(), "grain group") {
		t.Fatalf("%v", err)
	}
}
