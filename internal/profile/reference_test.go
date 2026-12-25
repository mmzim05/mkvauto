package profile

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The reference check (#138): does a changed tuner still pick what it picked
// for Home Alone 2, the film the owner approved, and make the same output?
// testdata/reference-ha2 holds the record; its README says how to run this.
//
// The first two tests need nothing and always run. TestReferenceScenes needs
// the film's saved scene features, TestReferenceClips the 4 s scene clips.
// None needs the film.

const referenceDir = "testdata/reference-ha2"

// referenceGroups are the groups TestReferenceClips tunes: the 12 chosen to
// be most unlike each other (scripts/denoise-bench/subset.py), and two whose
// members left them for groups of their own (25, 43).
var referenceGroups = []int{25, 26, 35, 43, 57, 79, 82, 83, 115, 116, 118, 120, 121, 123}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func referenceJSON(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(referenceDir, name))
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// planCRFs is a plan's CRF by scene.
func planCRFs(plans []PresetPlan, preset string) map[int]int {
	out := map[int]int{}
	for _, p := range plans {
		if p.Name == preset {
			for _, s := range p.Scenes {
				out[s.Scene] = s.CRF
			}
		}
	}
	return out
}

// TestReferencePlan plans the presets again from the approved run's sweeps.
func TestReferencePlan(t *testing.T) {
	var ref TuningResult
	referenceJSON(t, "tuning.json", &ref)
	plans, err := PlanPresets(ref.Scenes, ref.Sweeps, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ref.Scenes) != 389 {
		t.Fatalf("%d scenes in the record, want 389", len(ref.Scenes))
	}
	for _, p := range PresetSlope {
		got, want := planCRFs(plans, p.Name), planCRFs(ref.Plans, p.Name)
		for _, sc := range ref.Scenes {
			if got[sc.ID] != want[sc.ID] || want[sc.ID] == 0 {
				t.Errorf("%s, scene %d (group %d): CRF %d, approved %d", p.Name, sc.ID, sc.Group, got[sc.ID], want[sc.ID])
			}
		}
	}
}

// TestReferenceFilmGrain joins the approved scenes' tables again.
func TestReferenceFilmGrain(t *testing.T) {
	var ref TuningResult
	referenceJSON(t, "tuning.json", &ref)
	var rec struct {
		Table string `json:"film_grain_table_sha256"`
	}
	referenceJSON(t, "record.json", &rec)
	grains := map[int]SceneGrain{}
	for _, d := range ref.Decisions {
		grains[d.Scene] = d.Grain
	}
	table, err := filmGrain(ref.Scenes, grains)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha([]byte(table)); got != rec.Table {
		t.Errorf("the film's grain table has SHA-256 %s, approved %s", got, rec.Table)
	}
}

// The scene features file: gzip of the samples, featInts numbers each. All
// but the contrast are counts of the sampled frame's pixels, so whole numbers.
const featInts = 16 + 7

func (s sampleFeat) ints() (out [featInts]int32) {
	const px, cells = passWidth * passHeight, (passWidth - 1) * (passHeight - 1)
	n := func(v float64) int32 { return int32(v + 0.5) }
	for i, h := range s.hist {
		out[i] = n(h * px)
	}
	copy(out[16:], []int32{n(s.dark * px), n(s.mid * px), n(s.bright * px), n(s.edge * cells), n(s.flat * cells),
		n(s.motion * px), n(s.contrast * 1e6)})
	return
}

func featOf(v [featInts]int32) (s sampleFeat) {
	const px, cells = passWidth * passHeight, (passWidth - 1) * (passHeight - 1)
	for i := range s.hist {
		s.hist[i] = float64(v[i]) / px
	}
	s.dark, s.mid, s.bright = float64(v[16])/px, float64(v[17])/px, float64(v[18])/px
	s.edge, s.flat = float64(v[19])/cells, float64(v[20])/cells
	s.motion, s.contrast = float64(v[21])/px, float64(v[22])/1e6
	return
}

// TestReferenceScenes finds the scenes, their clips' places and the groups
// again from the film's sampled features. Env: MKVAUTO_REFERENCE_FEATURES
// the features file; MKVAUTO_REFERENCE_FILM the film, to write that file.
func TestReferenceScenes(t *testing.T) {
	path := os.Getenv("MKVAUTO_REFERENCE_FEATURES")
	if path == "" {
		t.Skip("set MKVAUTO_REFERENCE_FEATURES")
	}
	if film := os.Getenv("MKVAUTO_REFERENCE_FILM"); film != "" {
		feats, err := sampleFeatures(context.Background(), film)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		for _, f := range feats {
			fmt.Fprintln(z, strings.Trim(fmt.Sprint(f.ints()), "[]"))
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Features string  `json:"scene_features_sha256"`
		Duration float64 `json:"duration"`
	}
	referenceJSON(t, "record.json", &rec)
	if got := sha(b); got != rec.Features {
		t.Errorf("%s has SHA-256 %s, the record says %s", path, got, rec.Features)
	}
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	var feats []sampleFeat
	for _, line := range strings.Split(strings.TrimSpace(string(text)), "\n") {
		var v [featInts]int32
		for i, f := range strings.Fields(line) {
			n, err := strconv.Atoi(f)
			if err != nil {
				t.Fatal(err)
			}
			v[i] = int32(n)
		}
		feats = append(feats, featOf(v))
	}
	pass, err := buildPass(feats, rec.Duration, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ref TuningResult
	referenceJSON(t, "tuning.json", &ref)
	var groups []PassGroup
	referenceJSON(t, "groups.json", &groups)
	if len(pass.Scenes) != len(ref.Scenes) {
		t.Errorf("%d scenes, approved %d", len(pass.Scenes), len(ref.Scenes))
	}
	for i := range min(len(pass.Scenes), len(ref.Scenes)) {
		g, w := pass.Scenes[i], ref.Scenes[i]
		if g.Start != w.Start || g.End != w.End || g.ClipAt != w.ClipAt {
			t.Errorf("scene %d: %g to %g s, clip at %g; approved %g to %g s, clip at %g",
				w.ID, g.Start, g.End, g.ClipAt, w.Start, w.End, w.ClipAt)
		}
	}
	if len(pass.Groups) != len(groups) {
		t.Errorf("%d groups, approved %d", len(pass.Groups), len(groups))
	}
	for i := range min(len(pass.Groups), len(groups)) {
		if !reflect.DeepEqual(pass.Groups[i].Scenes, groups[i].Scenes) {
			t.Errorf("group %d: scenes %v, approved %v", groups[i].ID, pass.Groups[i].Scenes, groups[i].Scenes)
		}
	}
}

// clipReference is what the tuner makes of the clips on one kind of machine.
type clipReference struct {
	Made  string            `json:"made"`
	Tools map[string]string `json:"tools"`
	// Scenes by ID.
	Scenes map[int]clipScene `json:"scenes"`
}

type clipScene struct {
	Group    int            `json:"group"`
	Denoiser string         `json:"denoiser"`
	Setting  float64        `json:"setting"`
	CRF      map[string]int `json:"crf"` // by preset
	Kept     float64        `json:"grain_kept"`
	Table    string         `json:"grain_table"`
	// Bytes and SHA256 are of the clip's encode's video packets, grain
	// table in; VMAF is the group's score at the balanced CRF, between
	// two swept CRFs in proportion.
	Bytes  int64   `json:"bytes"`
	SHA256 string  `json:"sha256"`
	VMAF   float64 `json:"vmaf_mean"`
}

// TestReferenceClips runs the tuner and the final encode on the clips of
// referenceGroups and compares every choice and the encodes with the saved
// ones. Env: MKVAUTO_REFERENCE_CLIPS the folder with the scene clips;
// MKVAUTO_REFERENCE_WORK a work folder, kept, to go on after a stop (default:
// a temporary one); MKVAUTO_TEST_JOBS groups side by side (default 2);
// MKVAUTO_REFERENCE_UPDATE=1 saves the result as the new reference.
// A machine with a GPU denoiser and one without make other choices, so each
// kind has its own file.
func TestReferenceClips(t *testing.T) {
	clips := os.Getenv("MKVAUTO_REFERENCE_CLIPS")
	if clips == "" {
		t.Skip("set MKVAUTO_REFERENCE_CLIPS")
	}
	ctx := context.Background()
	jobs, _ := strconv.Atoi(os.Getenv("MKVAUTO_TEST_JOBS"))
	if jobs < 1 {
		jobs = 2
	}
	var film TuningResult
	referenceJSON(t, "tuning.json", &film)
	var groups []PassGroup
	referenceJSON(t, "groups.json", &groups)
	groupOf := map[int]int{}
	for _, g := range groups {
		for _, id := range g.Scenes {
			groupOf[id] = g.ID
		}
	}
	pass := &ScenePass{Groups: groups}
	for _, sc := range film.Scenes {
		sc.Group = groupOf[sc.ID] // before the denoise split the groups
		pass.Scenes = append(pass.Scenes, sc)
	}
	pass = pass.subset(referenceGroups)

	dir := os.Getenv("MKVAUTO_REFERENCE_WORK")
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	clips, err := filepath.Abs(clips)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(clips, filepath.Join(dir, "clips")); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	if err := writePassFiles(dir, pass); err != nil {
		t.Fatal(err)
	}
	checkClips(t, dir, pass)

	kind := "cpu"
	if ok, why := GPUDenoise(ctx); ok {
		kind = "gpu"
	} else {
		t.Logf("no GPU denoiser (%s): compared with the CPU reference", why)
	}
	warned := false
	// SVT-AV1 with enable-tf 2 writes a slightly different file each time when
	// it uses more than one thread, and the CRF choices and grain tables follow.
	extra := maps.Clone(DefaultEncoderExtra)
	extra["lp"] = "1"
	deps := NewTuneDeps(RealOptions{Extra: extra, Progress: func(s string) { t.Log(s) }, Score: NewScorer(ctx, func(m string) {
		warned = true
		t.Error(m)
	})})
	res, err := RunTuning(ctx, dir, TuneSettings{Preset: "balanced", Jobs: jobs, Title: "reference"}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if warned {
		t.Fatal("a metric is missing: the choices would not be the tuner's")
	}
	got := clipReference{Made: time.Now().Format("2006-01-02"), Tools: referenceTools(t), Scenes: map[int]clipScene{}}
	vmaf := map[int]StrengthMap{} // by group: VMAF at each swept CRF
	for _, sw := range res.Sweeps {
		for _, p := range sw.Points {
			vmaf[sw.Group] = append(vmaf[sw.Group], StrengthPoint{Setting: p.CRF, Share: p.Scores["vmaf_mean"]})
		}
	}
	for i, d := range res.Decisions {
		cs := clipScene{Group: d.Group, Denoiser: d.Denoise.Denoiser, Setting: d.Denoise.Setting,
			Kept: d.Grain.Kept, Table: d.Grain.Table, CRF: map[string]int{}}
		for _, p := range PresetSlope {
			cs.CRF[p.Name] = planCRFs(res.Plans, p.Name)[d.Scene]
		}
		cs.VMAF = vmaf[d.Group].Share(float64(cs.CRF["balanced"]))
		cs.Bytes, cs.SHA256 = encodeClip(t, dir, res, i)
		got.Scenes[d.Scene] = cs
	}

	// Against the film: its denoise ran on a GPU, and its grain was measured
	// on the film, so this is told, not tested.
	filmCRF, same := planCRFs(film.Plans, "balanced"), 0
	for _, d := range film.Decisions {
		if g, ok := got.Scenes[d.Scene]; ok {
			if g.Denoiser == d.Denoise.Denoiser && g.Setting == d.Denoise.Setting && g.CRF["balanced"] == filmCRF[d.Scene] {
				same++
				continue
			}
			t.Logf("scene %d: %s %.3f, CRF %d; the approved film has %s %.3f, CRF %d", d.Scene, g.Denoiser, g.Setting,
				g.CRF["balanced"], d.Denoise.Denoiser, d.Denoise.Setting, filmCRF[d.Scene])
		}
	}
	t.Logf("denoise and balanced CRF as in the approved film: %d of %d scenes", same, len(got.Scenes))

	file := filepath.Join(referenceDir, "clips-"+kind+".json")
	if os.Getenv("MKVAUTO_REFERENCE_UPDATE") != "" {
		b, err := json.MarshalIndent(got, "", " ")
		if err == nil {
			err = os.WriteFile(file, append(b, '\n'), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("saved as the new reference: %s", file)
		return
	}
	var want clipReference
	referenceJSON(t, filepath.Base(file), &want)
	for name, v := range want.Tools {
		if got.Tools[name] != v {
			t.Logf("%s is %q here, the reference was made with %q: a difference may come from that", name, got.Tools[name], v)
		}
	}
	for _, line := range compareClips(got.Scenes, want.Scenes) {
		t.Error(line)
	}
}

// compareClips says what differs, one line per scene and choice.
func compareClips(got, want map[int]clipScene) (out []string) {
	for id := range got {
		if _, ok := want[id]; !ok {
			out = append(out, fmt.Sprintf("scene %d is not in the reference", id))
		}
	}
	for id, w := range want {
		g, ok := got[id]
		if !ok {
			out = append(out, fmt.Sprintf("scene %d is missing", id))
			continue
		}
		say := func(f string, a ...any) { out = append(out, fmt.Sprintf("scene %d: ", id)+fmt.Sprintf(f, a...)) }
		if g.Group != w.Group {
			say("group %d, reference %d", g.Group, w.Group)
		}
		if g.Denoiser != w.Denoiser || g.Setting != w.Setting {
			say("denoise %q %g, reference %q %g", g.Denoiser, g.Setting, w.Denoiser, w.Setting)
		}
		if !reflect.DeepEqual(g.CRF, w.CRF) {
			say("CRF %v, reference %v", g.CRF, w.CRF)
		}
		if g.Table != w.Table {
			say("another grain table: %.1f%% of the raw's grain, reference %.1f%%", 100*g.Kept, 100*w.Kept)
		}
		if g.SHA256 != w.SHA256 {
			say("another encode: %d bytes%s; reference %d bytes%s", g.Bytes, vmafText(g.VMAF), w.Bytes, vmafText(w.VMAF))
		}
	}
	return out
}

func vmafText(v float64) string {
	if v == 0 {
		return ""
	}
	return fmt.Sprintf(", VMAF %.2f", v)
}

// checkClips makes sure the clips are the approved run's.
func checkClips(t *testing.T, dir string, pass *ScenePass) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(referenceDir, "clips.sha256"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			want[f[1]] = f[0]
		}
	}
	for _, sc := range pass.Scenes {
		f, err := os.Open(filepath.Join(dir, sc.Clip))
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := hex.EncodeToString(h.Sum(nil)); got != want[filepath.Base(sc.Clip)] {
			t.Fatalf("%s is not the approved run's clip (SHA-256 %s)", sc.Clip, got)
		}
	}
}

// encodeClip makes the final encode of decision i's clip as RunFinal makes a
// film, and returns its video packets' size and SHA-256.
func encodeClip(t *testing.T, dir string, res *TuningResult, i int) (int64, string) {
	t.Helper()
	ctx := context.Background()
	d, one := res.Decisions[i], *res
	clip := filepath.Join(dir, res.Scenes[i].Clip)
	fps, frames, err := TuneFilm(ctx, clip)
	if err != nil {
		t.Fatal(err)
	}
	one.Scenes = []PassScene{{ID: d.Scene, End: float64(frames) / fps}}
	one.Decisions = []SceneDecision{d}
	if one.FilmGrain, err = filmGrain(one.Scenes, map[int]SceneGrain{d.Scene: d.Grain}); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "encode", fmt.Sprint(d.Scene))
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(work, "out.mkv")
	if _, err := RunFinal(ctx, clip, work, out, fps, frames, &one, nil, FinalDeps{}); err != nil {
		t.Fatalf("encode scene %d: %v", d.Scene, err)
	}
	// raw packets: the Matroska file itself has a random ID
	packets, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-i", out,
		"-map", "0:v:0", "-c", "copy", "-f", "data", "-").Output()
	if err != nil || len(packets) == 0 {
		t.Fatalf("read the encode of scene %d: %v", d.Scene, err)
	}
	return int64(len(packets)), sha(packets)
}

// referenceTools are the versions a choice or an encode can depend on.
func referenceTools(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{"cvvdp_frames": os.Getenv("MKVAUTO_CVVDP_FRAMES")}
	for name, cmd := range map[string][]string{
		"SvtAv1EncApp": {"SvtAv1EncApp", "--version"},
		"ffmpeg":       {"ffmpeg", "-version"},
		"opencv":       {PythonCommand(), "-c", "import cv2; print(cv2.__version__)"},
	} {
		b, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name], _, _ = strings.Cut(strings.TrimSpace(string(b)), "\n")
	}
	return out
}
