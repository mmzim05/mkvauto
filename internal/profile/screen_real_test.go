package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mmzim/mkvauto/internal/tools"
)

// screenParams are the SVT-AV1 settings screened one at a time against the
// default (phase 3, #126). The default of each is in its comment.
var screenParams = []ScreenParam{
	{Name: "preset", Values: []string{"6", "7", "10"}}, // 8
	{Name: "enable-variance-boost", Values: []string{"1"}},
	{Name: "variance-boost-strength", Values: []string{"1", "3", "4"}, With: map[string]string{"enable-variance-boost": "1"}},
	{Name: "variance-octile", Values: []string{"3", "7"}, With: map[string]string{"enable-variance-boost": "1"}},
	{Name: "variance-boost-curve", Values: []string{"1", "2"}, With: map[string]string{"enable-variance-boost": "1"}},
	{Name: "tune", Values: []string{"0", "2", "4"}},
	{Name: "enable-qm", Values: []string{"1"}},
	{Name: "qm-min", Values: []string{"0", "4", "12"}, With: map[string]string{"enable-qm": "1"}},
	{Name: "tf-strength", Values: []string{"1", "2", "4"}},
	{Name: "enable-tf", Values: []string{"0", "2"}},
	{Name: "sharpness", Values: []string{"-3", "3"}},
	{Name: "luminance-qp-bias", Values: []string{"20", "50", "80"}},
	{Name: "aq-mode", Values: []string{"0", "1"}},
	{Name: "enable-cdef", Values: []string{"0"}},
	{Name: "enable-restoration", Values: []string{"0"}},
	{Name: "enable-dlf", Values: []string{"0", "2"}},
	{Name: "hierarchical-levels", Values: []string{"4"}},
	{Name: "keyint", Values: []string{"-1", "120"}},
}

// TestScreenRealGroups screens the encoder settings on real clips. Env:
// MKVAUTO_TEST_TUNE a tune folder with tuning.json and its denoised clips,
// MKVAUTO_TEST_OUT the result file (JSON), MKVAUTO_TEST_JOBS groups side by
// side (default 2), MKVAUTO_TEST_PRESET the plan whose CRFs are used
// (default balanced). Each group's leader clip, denoised, at its chosen CRF.
func TestScreenRealGroups(t *testing.T) {
	dir, out := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_OUT")
	if dir == "" || out == "" {
		t.Skip("set MKVAUTO_TEST_TUNE and MKVAUTO_TEST_OUT")
	}
	jobs, _ := strconv.Atoi(os.Getenv("MKVAUTO_TEST_JOBS"))
	if jobs < 1 {
		jobs = 2
	}
	preset := os.Getenv("MKVAUTO_TEST_PRESET")
	if preset == "" {
		preset = "balanced"
	}
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res TuningResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	sweeps := map[int]GroupSweep{}
	for _, s := range res.Sweeps {
		sweeps[s.Group] = s
	}
	type job struct {
		group, scene int
		crf          float64
	}
	var list []job
	seen := map[int]bool{}
	for _, pl := range res.Plans {
		if pl.Name != preset {
			continue
		}
		for _, s := range pl.Scenes {
			if !seen[s.Group] {
				seen[s.Group] = true
				list = append(list, job{s.Group, s.Scene, float64(s.CRF)})
			}
		}
	}
	if len(list) == 0 {
		t.Fatalf("no plan %q", preset)
	}
	params := screenParams
	if only := os.Getenv("MKVAUTO_TEST_ONLY"); only != "" { // comma list of setting names
		params = nil
		for _, sp := range screenParams {
			if strings.Contains(","+only+",", ","+sp.Name+",") {
				params = append(params, sp)
			}
		}
	}
	ctx := context.Background()
	score := NewScorer(ctx, func(msg string) { t.Log(msg) })
	type groupOut struct {
		Group   int
		CRF     float64
		Results []ScreenResult
	}
	var mu sync.Mutex
	var all []groupOut
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for _, j := range list {
		clips, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "denoised", "scene-"+strings.Repeat("0", 4-len(strconv.Itoa(j.scene)))+strconv.Itoa(j.scene)+".mkv"))
		if len(clips) == 0 { // no denoiser chosen: the raw clip
			clips = []string{filepath.Join(dir, "clips", "scene-"+strings.Repeat("0", 4-len(strconv.Itoa(j.scene)))+strconv.Itoa(j.scene)+".mkv")}
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(j job, clip string) {
			defer wg.Done()
			defer func() { <-sem }()
			r := SweepRunner{Encode: SVTEncode, Score: score, WorkDir: t.TempDir()}
			rs, err := r.Screen(ctx, []string{clip}, EncodeParams{CRF: j.crf, Preset: 8}, params, sweeps[j.group], DefaultMetrics)
			if err != nil {
				t.Errorf("group %d: %v", j.group, err)
			}
			mu.Lock()
			all = append(all, groupOut{j.group, j.crf, rs})
			bb, _ := json.MarshalIndent(all, "", " ")
			os.WriteFile(out, bb, 0o644)
			mu.Unlock()
			t.Logf("group %d screened (%d results)", j.group, len(rs))
		}(j, clips[0])
	}
	wg.Wait()
}

// TestGrainPreview writes, for each group of MKVAUTO_TEST_GROUPS (comma
// list), the denoised leader clip encoded at the group's chosen CRF with and
// without the group's grain table, into MKVAUTO_TEST_OUT (a folder), to look
// at the grain on the encode (phase 3 and 4, #123).
func TestGrainPreview(t *testing.T) {
	dir, out, groups := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_PREVIEW"), os.Getenv("MKVAUTO_TEST_GROUPS")
	if dir == "" || out == "" || groups == "" {
		t.Skip("set MKVAUTO_TEST_TUNE, MKVAUTO_TEST_PREVIEW and MKVAUTO_TEST_GROUPS")
	}
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res TuningResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	gs, err := tools.Grav1synth()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(out, 0o755)
	want := map[int]bool{}
	for _, g := range strings.Split(groups, ",") {
		n, _ := strconv.Atoi(g)
		want[n] = true
	}
	for _, pl := range res.Plans {
		if pl.Name != "balanced" {
			continue
		}
		done := map[int]bool{}
		for _, s := range pl.Scenes {
			if !want[s.Group] || done[s.Group] {
				continue
			}
			done[s.Group] = true
			name := "scene-" + strings.Repeat("0", 4-len(strconv.Itoa(s.Scene))) + strconv.Itoa(s.Scene) + ".mkv"
			clips, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "denoised", name))
			if len(clips) == 0 {
				clips = []string{filepath.Join(dir, "clips", name)}
			}
			plain := filepath.Join(out, "g"+strconv.Itoa(s.Group)+"-nograin.mkv")
			if _, err := SVTEncode(context.Background(), clips[0], EncodeParams{CRF: float64(s.CRF), Preset: 8}, plain); err != nil {
				t.Fatal(err)
			}
			var sg savedGrain
			gb, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(clips[0])), "grain-"+strconv.Itoa(s.Group)+".json"))
			if err := json.Unmarshal(gb, &sg); err != nil {
				t.Fatalf("grain of group %d: %v", s.Group, err)
			}
			g := sg.Grains[s.Scene]
			if g.Table == "" {
				t.Logf("group %d has no grain", s.Group)
				continue
			}
			withGrain := filepath.Join(out, "g"+strconv.Itoa(s.Group)+"-grain.mkv")
			if err := applyGrainTable(context.Background(), gs, plain, withGrain, scaleGrainTable(g.Table, g.Scale)); err != nil {
				t.Fatal(err)
			}
			t.Logf("group %d scene %d crf %d grain x%.2f -> %s", s.Group, s.Scene, s.CRF, g.Scale, withGrain)
		}
	}
}

// compareConfigs are the SVT-AV1 settings sets swept at several CRFs and
// compared at matched quality (phase 3, #123); the default is added.
var compareConfigs = map[string]map[string]string{
	"default":            {},
	"tune0":              {"tune": "0"},
	"tune0-tf2":          {"tune": "0", "enable-tf": "2"},
	"tune0-tf0":          {"tune": "0", "enable-tf": "0"},
	"tune0-tf2-dlf2-aq0": {"tune": "0", "enable-tf": "2", "enable-dlf": "2", "aq-mode": "0"},
	"tune0-tf2-qm4":      {"tune": "0", "enable-tf": "2", "enable-qm": "1", "qm-min": "4"},
}

// TestCompareConfigs sweeps each config of compareConfigs on each group's
// denoised leader clip at the chosen CRF -6, -3, 0, +3, +6 and writes every
// point (MKVAUTO_TEST_TUNE, MKVAUTO_TEST_OUT, MKVAUTO_TEST_JOBS as for
// TestScreenRealGroups). scripts/denoise-bench/config_compare.py reads it.
func TestCompareConfigs(t *testing.T) {
	dir, out := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_OUT")
	if dir == "" || out == "" {
		t.Skip("set MKVAUTO_TEST_TUNE and MKVAUTO_TEST_OUT")
	}
	jobs, _ := strconv.Atoi(os.Getenv("MKVAUTO_TEST_JOBS"))
	if jobs < 1 {
		jobs = 2
	}
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res TuningResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	score := NewScorer(ctx, func(msg string) { t.Log(msg) })
	type groupOut struct {
		Group   int
		CRF     float64
		Configs map[string][]SweepPoint
	}
	var mu sync.Mutex
	var all []groupOut
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	seen := map[int]bool{}
	for _, pl := range res.Plans {
		if pl.Name != "balanced" {
			continue
		}
		for _, s := range pl.Scenes {
			if seen[s.Group] {
				continue
			}
			seen[s.Group] = true
			name := "scene-" + strings.Repeat("0", 4-len(strconv.Itoa(s.Scene))) + strconv.Itoa(s.Scene) + ".mkv"
			clips, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "denoised", name))
			if len(clips) == 0 {
				clips = []string{filepath.Join(dir, "clips", name)}
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(group int, crf float64, clip string) {
				defer wg.Done()
				defer func() { <-sem }()
				r := SweepRunner{Encode: SVTEncode, Score: score, WorkDir: t.TempDir()}
				g := groupOut{Group: group, CRF: crf, Configs: map[string][]SweepPoint{}}
				var crfs []float64
				for _, d := range []float64{-6, -3, 0, 3, 6} {
					crfs = append(crfs, crf+d)
				}
				for name, extra := range compareConfigs {
					sw, err := r.Sweep(ctx, group, []string{clip}, EncodeParams{Preset: 8, Extra: extra}, crfs)
					if err != nil {
						t.Errorf("group %d %s: %v", group, name, err)
						continue
					}
					g.Configs[name] = sw.Points
				}
				mu.Lock()
				all = append(all, g)
				bb, _ := json.MarshalIndent(all, "", " ")
				os.WriteFile(out, bb, 0o644)
				mu.Unlock()
				t.Logf("group %d compared", group)
			}(s.Group, float64(s.CRF), clips[0])
		}
	}
	wg.Wait()
}

// TestEncodeDetailKept encodes each group's denoised leader clip at several
// CRFs and measures with the denoise meter how much of the clip's own detail
// (flow-aligned, the denoise criterion) the encode keeps: a candidate for the
// metric that tells a visibly smoothed encode from an invisible one (#123).
// MKVAUTO_TEST_TUNE the tune folder, MKVAUTO_TEST_CASES "116:27,30,32;120:23,33".
func TestEncodeDetailKept(t *testing.T) {
	dir, cases := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_CASES")
	if dir == "" || cases == "" {
		t.Skip("set MKVAUTO_TEST_TUNE and MKVAUTO_TEST_CASES")
	}
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		t.Fatal(err)
	}
	var res TuningResult
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	sceneOf := map[int]int{}
	for _, pl := range res.Plans {
		if pl.Name == "balanced" {
			for _, s := range pl.Scenes {
				if _, ok := sceneOf[s.Group]; !ok {
					sceneOf[s.Group] = s.Scene
				}
			}
		}
	}
	ctx := context.Background()
	meter := PythonMeter{Python: os.Getenv("MKVAUTO_PYTHON")}
	for _, c := range strings.Split(cases, ";") {
		gs, list, _ := strings.Cut(c, ":")
		g, _ := strconv.Atoi(gs)
		name := "scene-" + strings.Repeat("0", 4-len(strconv.Itoa(sceneOf[g]))) + strconv.Itoa(sceneOf[g]) + ".mkv"
		clips, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "denoised", name))
		if len(clips) == 0 {
			clips = []string{filepath.Join(dir, "clips", name)}
		}
		ms, err := openMeter(ctx, meter, clips[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, cs := range strings.Split(list, ",") {
			crf, _ := strconv.ParseFloat(cs, 64)
			out := filepath.Join(t.TempDir(), "e.mkv")
			if _, err := SVTEncode(ctx, clips[0], EncodeParams{CRF: crf, Preset: res.Encoder.Preset, Extra: res.Encoder.Extra}, out); err != nil {
				t.Fatal(err)
			}
			m, err := ms.Test(ctx, out)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("group %d crf %g: detail kept %.4f noise %.4f ghost %.4f", g, crf, m.Detail/ms.Ref.Detail, m.Noise/max(ms.Ref.Noise, 1e-9), m.Ghost)
		}
		ms.Close()
	}
}

// TestGrainScaleSets compares the grain search with its strengths as they
// are and with a shorter set (#131: grain is the second biggest phase; on the
// 25 subset groups the coarse picks 0.3 and 0.45 never won and 1.4 often
// did): loss and time per leader scene. MKVAUTO_TEST_TUNE, MKVAUTO_TEST_GROUPS.
func TestGrainScaleSets(t *testing.T) {
	dir, groups := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_GROUPS")
	if dir == "" || groups == "" {
		t.Skip("set MKVAUTO_TEST_TUNE and MKVAUTO_TEST_GROUPS")
	}
	var pass struct {
		Groups []PassGroup `json:"groups"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "groups.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &pass.Groups); err != nil {
		t.Fatal(err)
	}
	leader := map[int]int{}
	for _, g := range pass.Groups {
		leader[g.ID] = g.Scenes[0]
	}
	sets := []struct {
		name          string
		scales, steps []float64
	}{
		{"now", tableScales, tableSteps},
		{"short", []float64{0.6, 0.9, 1.2, 1.5}, []float64{0.85, 0.93, 1.08, 1.17}},
	}
	defer func(a, b []float64) { tableScales, tableSteps = a, b }(tableScales, tableSteps)
	for _, gs := range strings.Split(groups, ",") {
		g, _ := strconv.Atoi(gs)
		name := fmt.Sprintf("scene-%04d.mkv", leader[g])
		den, _ := filepath.Glob(filepath.Join(dir, "ckpt-*", "denoised", name))
		if len(den) == 0 {
			t.Fatalf("group %d: no denoised clip", g)
		}
		for _, s := range sets {
			tableScales, tableSteps = s.scales, s.steps
			start := time.Now()
			r, err := TuneSceneGrain(context.Background(), filepath.Join(dir, "clips", name), den[0], GrainOptions{Lossless: true, WorkDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("group %d %-5s: scale %.2f loss %.4f, %s", g, s.name, r.Scale, r.Loss, time.Since(start).Round(time.Second))
		}
	}
}
