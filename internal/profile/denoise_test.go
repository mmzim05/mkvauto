package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeMeter reads the filter a fake denoise wrote into the "clip" and
// answers from a model: sigma s removes 1-exp(-s/3) of the noise and a
// share s/12 of the detail.
type fakeMeter struct{ noise, detail float64 }

func (f fakeMeter) Measure(_ context.Context, ref string, tests []string) (NoiseDetail, []NoiseDetail, error) {
	base := NoiseDetail{Noise: f.noise, Detail: f.detail, Coverage: 1}
	var out []NoiseDetail
	for _, t := range tests {
		b, err := os.ReadFile(t)
		if err != nil {
			return base, nil, err
		}
		s := 0.0
		if i := strings.Index(string(b), "sigma="); i >= 0 {
			s = atof(string(b)[i+6:])
		}
		out = append(out, NoiseDetail{Noise: f.noise * math.Exp(-s/3), Detail: f.detail * (1 - s/12), Coverage: 1})
	}
	return base, out, nil
}

func atof(s string) float64 {
	var v float64
	for i := len(s); i > 0; i-- {
		if _, err := fmt.Sscan(s[:i], &v); err == nil {
			return v
		}
	}
	return 0
}

func fakeOptions(t *testing.T, m NoiseMeter) DenoiseOptions {
	return DenoiseOptions{
		Meter:         m,
		ExcerptFrames: -1,
		WorkDir:       t.TempDir(),
		Denoisers: []Denoiser{{Name: "fft", Max: 12,
			Filter: func(s float64) string { return "fftdnoiz=sigma=" + g(s) },
			Map:    StrengthMap{{0, 0}, {3, 0.63}, {12, 0.98}}}},
		Denoise: func(_ context.Context, _, out, filter string) error {
			return os.WriteFile(out, []byte(filter), 0o644)
		},
	}
}

func TestStrengthMapGoesBothWays(t *testing.T) {
	m := StrengthMap{{0, 0}, {2, 0.5}, {4, 0.9}}
	if got := m.Share(3); math.Abs(got-0.7) > 1e-9 {
		t.Errorf("share at 3: %v", got)
	}
	if got := m.SettingFor(0.7); math.Abs(got-3) > 1e-9 {
		t.Errorf("setting for .7: %v", got)
	}
	if m.Share(10) != 0.9 || m.SettingFor(2) != 4 {
		t.Error("beyond the measured range the end point holds")
	}
}

func TestTuneDenoiseFindsTheStrongestSettingThatKeepsTheDetail(t *testing.T) {
	// detail kept = 1 - s/12 >= .95 up to s = 0.6
	choice, err := TuneDenoise(context.Background(), "clip.mkv", fakeOptions(t, fakeMeter{noise: 10, detail: 4}))
	if err != nil {
		t.Fatal(err)
	}
	if choice.Denoiser != "fft" || choice.Setting > 0.6+1e-9 || choice.Setting < 0.5 {
		t.Fatalf("choice %+v", choice)
	}
	if choice.Detail < DefaultDetailKept {
		t.Errorf("detail kept %v is under the criterion", choice.Detail)
	}
}

func TestAClipWhoseNoiseCannotBeRemovedInPeaceIsLeftAlone(t *testing.T) {
	opt := fakeOptions(t, fakeMeter{noise: 10, detail: 4})
	opt.Criterion = func(ref, test NoiseDetail) bool { return false }
	choice, err := TuneDenoise(context.Background(), "clip.mkv", opt)
	if err != nil || choice.Denoiser != "" || choice.Reason == "" {
		t.Fatalf("%+v %v", choice, err)
	}
}

func TestCheckMembersReturnsTheClipsThatFail(t *testing.T) {
	opt := fakeOptions(t, fakeMeter{noise: 10, detail: 4})
	calls := 0
	opt.Criterion = func(ref, test NoiseDetail) bool { calls++; return calls != 2 }
	failed, err := CheckMembers(context.Background(), DenoiseChoice{Denoiser: "fft", Setting: 1}, []string{"a", "b", "c"}, opt)
	if err != nil || len(failed) != 1 || failed[0] != "b" {
		t.Fatalf("%v %v", failed, err)
	}
}

func TestParseMeasure(t *testing.T) {
	ref, out, err := parseMeasure("r\t2.5\t1.5\t0.9\nt\t1.0\t1.4\t0.9\n", 1)
	if err != nil || ref.Noise != 2.5 || out[0].Detail != 1.4 {
		t.Fatalf("%+v %+v %v", ref, out, err)
	}
	if _, _, err := parseMeasure("r\t1\t1\t1\n", 1); err == nil {
		t.Error("a missing line is an error")
	}
}

func TestPipeChunkFeedsTheEncoderWithoutAFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i",
		"testsrc=s=160x90:r=24:d=3", "-c:v", "libx264", src).CombinedOutput(); err != nil {
		t.Skipf("no test film: %v %s", err, b)
	}
	out := filepath.Join(dir, "out.y4m")
	if err := PipeChunk(context.Background(), src, 1, 2, "hqdn3d=2:1.5:3:3", []string{"sh", "-c", "cat > " + out}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(out)
	if err != nil || st.Size() < 24*160*90 {
		t.Fatalf("piped output %v %v", st, err)
	}
	if err := PipeChunk(context.Background(), src, 1, 2, "", []string{"false"}); err == nil {
		t.Error("an encoder that fails is an error")
	}
}

// MKVAUTO_TEST_CLIP is a clip to tune on for real (with MKVAUTO_TEST_PYTHON,
// a Python that has opencv and numpy); ffmpeg and ffprobe come from the PATH.
func TestTuneDenoiseOnARealClip(t *testing.T) {
	clips := os.Getenv("MKVAUTO_TEST_CLIP") // one or more, comma separated
	if clips == "" {
		t.Skip("MKVAUTO_TEST_CLIP not set")
	}
	ctx := context.Background()
	meter := PythonMeter{Python: os.Getenv("MKVAUTO_TEST_PYTHON")}
	if err := meter.Check(ctx); err != nil {
		t.Fatal(err)
	}
	ok, why := GPUDenoise(ctx)
	t.Logf("GPU denoise: %v %s", ok, why)
	for _, clip := range strings.Split(clips, ",") {
		start := time.Now()
		choice, err := TuneDenoise(ctx, clip, DenoiseOptions{Meter: meter, WorkDir: t.TempDir(),
			Denoisers: ActiveDenoisers(ctx), Size: quickSize})
		if err != nil {
			t.Fatal(err)
		}
		choice.Series = nil
		t.Logf("%s: %+v in %s", clip, choice, time.Since(start).Round(time.Second))
	}
}

func TestHwFilterSplitsTheDeviceFromTheGraph(t *testing.T) {
	opts, vf := hwFilter(VulkanDenoiser.Filter(2))
	if len(opts) != 4 || opts[0] != "-init_hw_device" || strings.HasPrefix(vf, hwVulkan) || !strings.Contains(vf, "nlmeans_vulkan=s=2,") {
		t.Errorf("%v %q", opts, vf)
	}
	if opts, vf := hwFilter("hqdn3d=4:3:6:6"); opts != nil || vf != "hqdn3d=4:3:6:6" {
		t.Errorf("a CPU filter must pass as it is: %v %q", opts, vf)
	}
	var found bool
	for _, d := range AllDenoisers() {
		found = found || d.Name == "nlmeans_vulkan"
	}
	if !found {
		t.Error("a stored choice naming the Vulkan denoiser must resolve")
	}
}

func TestTheSmallestEncodeWinsAmongCandidatesThatKeepTheDetail(t *testing.T) {
	o := fakeOptions(t, fakeMeter{noise: 10, detail: 4})
	o.Denoisers = append(o.Denoisers, Denoiser{Name: "small", Max: 12,
		Filter: func(s float64) string { return "small:sigma=" + g(s) },
		Map:    StrengthMap{{0, 0}, {3, 0.63}, {12, 0.98}}})
	o.Size = func(_ context.Context, clip string) (int64, error) {
		b, err := os.ReadFile(clip)
		switch {
		case err != nil:
			return 1000, nil // the undenoised clip
		case strings.HasPrefix(string(b), "small:"):
			return 500, nil
		}
		return 800, nil
	}
	choice, err := TuneDenoise(context.Background(), "clip.mkv", o)
	if err != nil {
		t.Fatal(err)
	}
	if choice.Denoiser != "small" || math.Abs(choice.SizeRatio-0.5) > 1e-9 {
		t.Errorf("want the smaller encode: %+v", choice)
	}
}

func TestGhostingFailsTheDefaultCriterionAndTheFifthColumnIsRead(t *testing.T) {
	ref, tests, err := parseMeasure("r\t1\t2\t0.9\t0\nt\t0.5\t1.95\t0.9\t0.14\n", 1)
	if err != nil || tests[0].Ghost != 0.14 {
		t.Fatalf("%v %+v", err, tests)
	}
	o := DenoiseOptions{}
	o.defaults()
	if o.Criterion(ref, tests[0]) {
		t.Error("a ghosting clip must fail even when it keeps the detail")
	}
	tests[0].Ghost = 0.02
	if !o.Criterion(ref, tests[0]) {
		t.Error("a clean clip that keeps the detail must pass")
	}
	if _, _, err := parseMeasure("r\t1\t2\t0.9\n", 0); err != nil {
		t.Error("the old four-column line still reads")
	}
}

// TestMemberMeasures prints how each member of the groups in
// MKVAUTO_TEST_GROUPS does with its leader's saved choice (detail kept, ghost,
// passed): how marginal the failures are. MKVAUTO_TEST_TUNE is the tune folder.
func TestMemberMeasures(t *testing.T) {
	dir, groups := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_GROUPS")
	if dir == "" || groups == "" {
		t.Skip("set MKVAUTO_TEST_TUNE and MKVAUTO_TEST_GROUPS")
	}
	ctx := context.Background()
	meter := PythonMeter{Python: os.Getenv("MKVAUTO_PYTHON")}
	var gl []struct {
		ID     int   `json:"id"`
		Scenes []int `json:"scenes"`
	}
	var sl []struct {
		ID   int    `json:"id"`
		Clip string `json:"clip"`
	}
	for f, v := range map[string]interface{}{"groups.json": &gl, "scenes.json": &sl} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	clipOf := map[int]string{}
	for _, s := range sl {
		clipOf[s.ID] = filepath.Join(dir, s.Clip)
	}
	for _, g := range strings.Split(groups, ",") {
		id, _ := strconv.Atoi(g)
		var memo savedDenoise
		b, err := os.ReadFile(filepath.Join(dir, "denoise-search", "group-"+g+".json"))
		if err != nil || json.Unmarshal(b, &memo) != nil {
			t.Fatalf("group %s: no saved search: %v", g, err)
		}
		var clips []string
		for _, grp := range gl {
			if grp.ID == id {
				for _, sc := range grp.Scenes[1:] {
					clips = append(clips, clipOf[sc])
				}
			}
		}
		ms, err := MeasureMembers(ctx, memo.Choice, clips, DenoiseOptions{Meter: meter, WorkDir: t.TempDir(), Denoisers: AllDenoisers()})
		if err != nil {
			t.Fatal(err)
		}
		var line []string
		for _, m := range ms {
			mark := "ok"
			if !m.Passed() {
				mark = "FAIL"
			}
			line = append(line, fmt.Sprintf("%.2f/%.3f/%s", m.Kept, m.Ghost, mark))
		}
		t.Logf("group %d (%s %.2f): %s", id, memo.Choice.Denoiser, memo.Choice.Setting, strings.Join(line, " "))
	}
}

// TestGroupStrengthGrid measures, for each group of MKVAUTO_TEST_GROUPS, every
// scene (leader first) denoised with the leader's denoiser at several
// strengths around the leader's saved choice: detail kept and ghost, and the
// quick-encode size of the leader at each. MKVAUTO_TEST_TUNE is the tune
// folder (saved searches), MKVAUTO_TEST_OUT the JSON file written. The
// analysis (scripts/denoise-bench/member_options.py) compares ways to keep
// every member at 95% without ejecting half of them (#95, #123).
func TestGroupStrengthGrid(t *testing.T) {
	dir, groups, outFile := os.Getenv("MKVAUTO_TEST_TUNE"), os.Getenv("MKVAUTO_TEST_GROUPS"), os.Getenv("MKVAUTO_TEST_OUT")
	if dir == "" || groups == "" || outFile == "" {
		t.Skip("set MKVAUTO_TEST_TUNE, MKVAUTO_TEST_GROUPS and MKVAUTO_TEST_OUT")
	}
	ctx := context.Background()
	meter := PythonMeter{Python: os.Getenv("MKVAUTO_PYTHON")}
	var gl []struct {
		ID     int   `json:"id"`
		Scenes []int `json:"scenes"`
	}
	var sl []struct {
		ID   int    `json:"id"`
		Clip string `json:"clip"`
	}
	for f, v := range map[string]interface{}{"groups.json": &gl, "scenes.json": &sl} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	clipOf := map[int]string{}
	for _, s := range sl {
		clipOf[s.ID] = filepath.Join(dir, s.Clip)
	}
	type cell struct{ Kept, Ghost float64 }
	type groupOut struct {
		Group    int
		Denoiser string
		Share0   float64
		Shares   []float64
		Sizes    []float64 // leader quick size at each share over the undenoised one
		Members  [][]cell  // [scene][share]; scene 0 is the leader
	}
	var all []groupOut
	opt := DenoiseOptions{Meter: meter, WorkDir: t.TempDir(), Denoisers: AllDenoisers()}
	opt.defaults()
	offsets := []float64{0, -0.03, -0.06, -0.09, -0.13}
	for _, g := range strings.Split(groups, ",") {
		id, _ := strconv.Atoi(g)
		var memo savedDenoise
		b, err := os.ReadFile(filepath.Join(dir, "denoise-search", "group-"+g+".json"))
		if err != nil || json.Unmarshal(b, &memo) != nil {
			t.Fatalf("group %s: no saved search: %v", g, err)
		}
		if memo.Choice.Denoiser == "" {
			continue
		}
		var d Denoiser
		for _, x := range opt.Denoisers {
			if x.Name == memo.Choice.Denoiser {
				d = x
			}
		}
		var clips []string
		for _, grp := range gl {
			if grp.ID == id {
				for _, sc := range grp.Scenes {
					clips = append(clips, clipOf[sc])
				}
			}
		}
		share0 := d.Map.Share(memo.Choice.Setting)
		go0 := groupOut{Group: id, Denoiser: d.Name, Share0: share0, Members: make([][]cell, len(clips))}
		// leader sizes
		ex, done, err := opt.excerpt(ctx, clips[0], "grid-ex.mkv")
		if err != nil {
			t.Fatal(err)
		}
		rawSize, err := quickSize(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		for _, off := range offsets {
			share := max(0.02, share0+off)
			go0.Shares = append(go0.Shares, share)
			setting := d.clamp(d.Map.SettingFor(share))
			out := filepath.Join(opt.WorkDir, "grid-den.mkv")
			if err := opt.Denoise(ctx, ex, out, d.Filter(setting)); err != nil {
				t.Fatal(err)
			}
			sz, err := quickSize(ctx, out)
			os.Remove(out)
			if err != nil {
				t.Fatal(err)
			}
			go0.Sizes = append(go0.Sizes, float64(sz)/float64(rawSize))
			ms, err := MeasureMembers(ctx, DenoiseChoice{Denoiser: d.Name, Setting: setting}, clips, opt)
			if err != nil {
				t.Fatal(err)
			}
			for i, m := range ms {
				go0.Members[i] = append(go0.Members[i], cell{m.Kept, m.Ghost})
			}
		}
		done()
		all = append(all, go0)
		bb, _ := json.MarshalIndent(all, "", " ")
		os.WriteFile(outFile, bb, 0o644)
		t.Logf("group %d (%s, %d scenes) measured at %d strengths", id, d.Name, len(clips), len(offsets))
	}
}

func TestASoftwareVulkanDeviceIsNoGPU(t *testing.T) {
	sw := "[Vulkan @ 0x1]     0: llvmpipe (LLVM 19.1.7, 256 bits) (software) (0x0)\n" +
		"[Vulkan @ 0x1] Device 0 selected: llvmpipe (LLVM 19.1.7, 256 bits) (software) (0x0)\n"
	if ok, why := gpuUsable(sw, nil); ok || !strings.Contains(why, "llvmpipe") {
		t.Errorf("llvmpipe: ok %v, why %q", ok, why)
	}
	hw := "[Vulkan @ 0x1] Device 0 selected: NVIDIA GeForce RTX 4080 SUPER (discrete) (0x2702)\n"
	if ok, _ := gpuUsable(hw, nil); !ok {
		t.Error("a discrete GPU counts as no GPU")
	}
	if ok, why := gpuUsable("a\nNo device available\n", errors.New("exit status 1")); ok || !strings.Contains(why, "No device") {
		t.Errorf("failed run: ok %v, why %q", ok, why)
	}
}

// Stronger hqdn3d smears colours on fast motion, which no check sees (#141).
func TestHqdn3dStaysBelowTheStrengthThatSmearsColour(t *testing.T) {
	if got, want := DefaultDenoisers[0].FilterAt(1), "hqdn3d=5:3.75:7.5:7.5"; got != want {
		t.Errorf("the strongest hqdn3d is %s, want %s", got, want)
	}
}
