package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
	"github.com/mmzim/mkvauto/internal/tools"
)

// The tuning run (#121): phases 1 to 4 in one call, then the report. The
// heavy steps are TuneDeps functions, so the run's own logic (groups, member
// checks and splits, the parallel mode, the preset choice, the saved result)
// is tested with fakes, and the real steps are the ones built in #124 to
// #127. The final encode is RunFinal.

// TuneSettings are the choices the run takes from the app.
type TuneSettings struct {
	// Preset is "quality", "balanced" or "saver"; "" or "ask" asks the owner.
	Preset string
	// ParallelWithEncoder runs the grain pass (phase 4) at the same time as
	// the encoder sweeps (phase 3): the grain needs only phases 1 and 2.
	ParallelWithEncoder bool
	// DenoiseJobs is how many groups' denoise searches run side by side
	// (default 1).
	DenoiseJobs int
	// SweepClips is how many of a group's clips its CRF sweep encodes
	// (default 3: the leader and the next two).
	SweepClips int
	Plan       PlanOptions
	// ReportDir is the title's reports folder ("" writes no report).
	ReportDir string
	Title     string
}

// TuneDeps are the heavy steps of the run.
type TuneDeps struct {
	// Scenes is phase 1: scenes, groups and one raw clip per scene (Clip is
	// the path relative to dir).
	Scenes func(ctx context.Context, dir string) (*ScenePass, error)
	// Denoise is phase 2 for a group's leader clip (raw, absolute path).
	Denoise func(ctx context.Context, clip string) (DenoiseChoice, error)
	// Members checks a group's choice on its other clips and returns those
	// that fail (by position in clips).
	Members func(ctx context.Context, choice DenoiseChoice, clips []string) ([]int, error)
	// Apply writes the clip denoised by choice to out (a copy when choice
	// leaves the clip alone).
	Apply func(ctx context.Context, choice DenoiseChoice, in, out string) error
	// Sweep is phase 3 for a group: its CRF sweep on the denoised clips.
	Sweep func(ctx context.Context, group int, denoised []string) (GroupSweep, error)
	// Grain is phase 4 for one clip; GrainMembers checks it on a group's
	// others (failed by position), those are tuned alone with Grain.
	Grain        func(ctx context.Context, raw, denoised string) (SceneGrain, error)
	GrainMembers func(ctx context.Context, group SceneGrain, members []GrainClip) ([]int, error)
	// Ask lets the owner pick a preset (settings Preset ""/"ask"); nil with
	// "ask" is an error: a silent pick would be a hidden decision.
	Ask func(ctx context.Context, plans []PresetPlan) (string, error)
	// Progress says which step runs.
	Progress func(step string)
}

// SceneDecision is what the run decided for one scene.
type SceneDecision struct {
	Scene    int           `json:"scene"`
	Group    int           `json:"group"`
	Denoise  DenoiseChoice `json:"denoise"`
	Grain    SceneGrain    `json:"grain"`
	Denoised string        `json:"denoised"` // clip path, relative to the work folder
}

// TuningResult is the run's output, saved as tuning.json.
type TuningResult struct {
	Title      string          `json:"title"`
	Made       time.Time       `json:"made"`
	Duration   float64         `json:"duration"`
	Scenes     []PassScene     `json:"scenes"`
	Decisions  []SceneDecision `json:"decisions"`
	Sweeps     []GroupSweep    `json:"sweeps"`
	Plans      []PresetPlan    `json:"plans"`
	Chosen     string          `json:"chosen"`
	FilmGrain  string          `json:"film_grain"` // joined table text
	ReportPath string          `json:"report_path,omitempty"`
	Notes      []string        `json:"notes,omitempty"`
}

// RunTuning runs phases 1 to 4 on the film whose work is in dir, plans the
// three presets, gets the preset and writes tuning.json (and the PDF report).
func RunTuning(ctx context.Context, dir string, set TuneSettings, deps TuneDeps) (*TuningResult, error) {
	step := func(s string) {
		if deps.Progress != nil {
			deps.Progress(s)
		}
	}
	if set.SweepClips == 0 {
		set.SweepClips = 3
	}
	step("Scenes")
	pass, err := deps.Scenes(ctx, dir)
	if err != nil {
		return nil, err
	}
	res := &TuningResult{Title: set.Title, Made: time.Now(), Duration: pass.Duration}
	abs := func(rel string) string { return filepath.Join(dir, rel) }
	byID := map[int]*PassScene{}
	for i := range pass.Scenes {
		byID[pass.Scenes[i].ID] = &pass.Scenes[i]
	}

	// Phase 2: per group on the leader, members checked, failures leave.
	step("Denoise")
	choices := map[int]DenoiseChoice{} // by group
	groups := append([]PassGroup(nil), pass.Groups...)
	type groupDenoise struct {
		choice DenoiseChoice
		failed []int // positions among the group's other scenes
	}
	found := make([]groupDenoise, len(groups))
	// Each group's search is independent of the others, so DenoiseJobs of
	// them run side by side; the splits are applied below, in order.
	jobs := max(1, set.DenoiseJobs)
	var mu sync.Mutex
	started := time.Now()
	finished := 0
	egctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var firstErr error
	sem := make(chan struct{}, jobs)
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
		mu.Unlock()
	}
	for gi := range groups {
		grp := groups[gi]
		sem <- struct{}{}
		if egctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := func() error {
				leader := byID[grp.Scenes[0]]
				choice, err := deps.Denoise(egctx, abs(leader.Clip))
				if err != nil {
					return fmt.Errorf("denoise group %d: %w", grp.ID, err)
				}
				found[gi].choice = choice
				if len(grp.Scenes) > 1 && choice.Denoiser != "" {
					var clips []string
					for _, id := range grp.Scenes[1:] {
						clips = append(clips, abs(byID[id].Clip))
					}
					if found[gi].failed, err = deps.Members(egctx, choice, clips); err != nil {
						return fmt.Errorf("denoise members of group %d: %w", grp.ID, err)
					}
				}
				mu.Lock()
				finished++
				per := time.Since(started) / time.Duration(finished)
				step(fmt.Sprintf("Denoise group %d done (%d of %d, scene %d): %s, %s per group, ends in about %s",
					grp.ID, finished, len(groups), grp.Scenes[0], choice.Reason, timeText(per),
					timeText(per*time.Duration(len(groups)-finished))))
				mu.Unlock()
				return nil
			}(); err != nil {
				fail(err)
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for gi := 0; gi < len(found); gi++ {
		grp := groups[gi]
		choice := found[gi].choice
		if len(grp.Scenes) > 1 && choice.Denoiser != "" {
			keep := []int{grp.Scenes[0]}
			isFailed := map[int]bool{}
			for _, f := range found[gi].failed {
				isFailed[f] = true
			}
			for i, id := range grp.Scenes[1:] {
				if !isFailed[i] {
					keep = append(keep, id)
					continue
				}
				groups = append(groups, PassGroup{ID: len(groups) + 1, Scenes: []int{id}, Print: byID[id].Print})
				byID[id].Group = groups[len(groups)-1].ID
				res.Notes = append(res.Notes, fmt.Sprintf("scene %d left group %d (denoise did not hold) and is tuned alone", id, grp.ID))
			}
			groups[gi].Scenes = keep
		}
		choices[groups[gi].ID] = choice
	}
	// the denoised clips
	denoised := map[int]string{}
	if err := os.MkdirAll(filepath.Join(dir, "denoised"), 0o755); err != nil {
		return nil, err
	}
	for _, grp := range groups {
		for _, id := range grp.Scenes {
			rel := filepath.Join("denoised", fmt.Sprintf("scene-%04d.mkv", id))
			if err := deps.Apply(ctx, choices[grp.ID], abs(byID[id].Clip), abs(rel)); err != nil {
				return nil, fmt.Errorf("denoise scene %d: %w", id, err)
			}
			denoised[id] = rel
		}
	}
	pass.Groups = groups

	// Phases 3 and 4: the sweeps and the grain, one after the other or side by side.
	var sweeps []GroupSweep
	grains := map[int]SceneGrain{}
	runSweeps := func(ctx context.Context) error {
		step("Encoder sweeps")
		for _, grp := range groups {
			var clips []string
			for _, id := range grp.Scenes[:min(len(grp.Scenes), set.SweepClips)] {
				clips = append(clips, abs(denoised[id]))
			}
			sw, err := deps.Sweep(ctx, grp.ID, clips)
			if err != nil {
				return fmt.Errorf("sweep group %d: %w", grp.ID, err)
			}
			sweeps = append(sweeps, sw)
		}
		return nil
	}
	runGrain := func(ctx context.Context) error {
		step("Grain")
		for _, grp := range groups {
			leader := grp.Scenes[0]
			sg, err := deps.Grain(ctx, abs(byID[leader].Clip), abs(denoised[leader]))
			if err != nil {
				return fmt.Errorf("grain group %d: %w", grp.ID, err)
			}
			grains[leader] = sg
			if len(grp.Scenes) < 2 {
				continue
			}
			var members []GrainClip
			for _, id := range grp.Scenes[1:] {
				members = append(members, GrainClip{Raw: abs(byID[id].Clip), Denoised: abs(denoised[id])})
			}
			failed, err := deps.GrainMembers(ctx, sg, members)
			if err != nil {
				return fmt.Errorf("grain members of group %d: %w", grp.ID, err)
			}
			isFailed := map[int]bool{}
			for _, f := range failed {
				isFailed[f] = true
			}
			for i, id := range grp.Scenes[1:] {
				if !isFailed[i] {
					grains[id] = sg
					continue
				}
				alone, err := deps.Grain(ctx, abs(byID[id].Clip), abs(denoised[id]))
				if err != nil {
					return fmt.Errorf("grain scene %d: %w", id, err)
				}
				grains[id] = alone
				res.Notes = append(res.Notes, fmt.Sprintf("scene %d has its own grain strength (group %d's did not fit)", id, grp.ID))
			}
		}
		return nil
	}
	if set.ParallelWithEncoder {
		var wg sync.WaitGroup
		var e1, e2 error
		pctx, cancel := context.WithCancel(ctx)
		wg.Add(2)
		go func() {
			defer wg.Done()
			e1 = runSweeps(pctx)
			if e1 != nil {
				cancel()
			}
		}()
		go func() {
			defer wg.Done()
			e2 = runGrain(pctx)
			if e2 != nil {
				cancel()
			}
		}()
		wg.Wait()
		cancel()
		if err := errors.Join(e1, e2); err != nil {
			return nil, err
		}
	} else {
		if err := runSweeps(ctx); err != nil {
			return nil, err
		}
		if err := runGrain(ctx); err != nil {
			return nil, err
		}
	}

	// Grain across the film: smooth the strengths, join the tables.
	scales := make([]float64, len(pass.Scenes))
	for i, sc := range pass.Scenes {
		scales[i] = grains[sc.ID].Scale
	}
	if moved := SmoothScales(scales, 0); moved > 0 {
		res.Notes = append(res.Notes, fmt.Sprintf("grain strength of %d scenes lowered to keep neighbours within x1.5", moved))
	}
	var tables []SceneTable
	for i, sc := range pass.Scenes {
		tables = append(tables, SceneTable{Start: sc.Start, Table: grains[sc.ID].Table, Scale: scales[i]})
	}
	if res.FilmGrain, err = JoinGrainTables(tables); err != nil {
		return nil, err
	}

	// Presets.
	step("Presets")
	plans, err := PlanPresets(pass.Scenes, sweeps, set.Plan)
	if err != nil {
		return nil, err
	}
	res.Plans = plans
	missing := map[string]bool{}
	var missingOrder []string
	for _, pl := range plans {
		for _, r := range pl.GroupReasons {
			// "group 3: metric left out: cvvdp: 0 sweep points, ..." is one fact for the film
			if i := strings.Index(r, "metric left out: "); i >= 0 {
				name := strings.SplitN(r[i+len("metric left out: "):], ":", 2)[0]
				if !missing[name] {
					missing[name] = true
					missingOrder = append(missingOrder, name)
				}
				continue
			}
			if len(res.Notes) < 200 {
				res.Notes = append(res.Notes, pl.Name+": "+r)
			}
		}
		if pl.Warning != "" {
			res.Notes = append(res.Notes, pl.Name+": WARNING: "+pl.Warning)
		}
	}
	if len(missingOrder) > 0 {
		res.Notes = append(res.Notes, "WARNING: not scored, so not in the CRF choice: "+strings.Join(missingOrder, ", "))
	}
	chosen, ask, err := PickPreset(plans, set.Preset)
	if err != nil {
		return nil, err
	}
	if ask {
		if deps.Ask == nil {
			return nil, errors.New("the preset is set to ask, but nothing can ask the owner")
		}
		name, err := deps.Ask(ctx, plans)
		if err != nil {
			return nil, fmt.Errorf("ask for the preset: %w", err)
		}
		if chosen, _, err = PickPreset(plans, name); err != nil {
			return nil, err
		}
	}
	res.Chosen = chosen.Name

	for _, sc := range pass.Scenes {
		res.Decisions = append(res.Decisions, SceneDecision{Scene: sc.ID, Group: sc.Group,
			Denoise: choices[sc.Group], Grain: grains[sc.ID], Denoised: denoised[sc.ID]})
	}
	res.Scenes, res.Sweeps = pass.Scenes, sweeps
	if set.ReportDir != "" {
		step("Report")
		rep := TuningReport{Title: set.Title, Date: res.Made, Sweeps: sweeps, Metrics: metricsOrDefault(set.Plan),
			Plans: plans, Chosen: res.Chosen, Ideal: idealOrDefault(set.Plan), Notes: res.Notes,
			Seconds: groupSeconds(pass), Denoise: map[int][]DenoiseSeries{}}
		for g, c := range choices {
			rep.Denoise[g] = c.Series
		}
		if res.ReportPath, err = WriteReport(set.ReportDir, rep); err != nil {
			return nil, fmt.Errorf("write the report: %w", err)
		}
	}
	data, err := json.MarshalIndent(res, "", " ")
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, "tuning.json"), data, 0o644); err != nil {
		return nil, err
	}
	return res, nil
}

func metricsOrDefault(o PlanOptions) []Metric {
	if o.Metrics != nil {
		return o.Metrics
	}
	return DefaultMetrics
}

func idealOrDefault(o PlanOptions) time.Duration {
	if o.Ideal != 0 {
		return o.Ideal
	}
	return 6 * time.Hour
}

func groupSeconds(p *ScenePass) map[int]float64 {
	m := map[int]float64{}
	for _, s := range p.Scenes {
		m[s.Group] += s.End - s.Start
	}
	return m
}

// FinalDeps are the parts of the final encode a caller can replace.
type FinalDeps struct {
	Encode   EncoderCommand // nil: SvtAv1App("", 6, nil)
	Grav1    string         // grav1synth ("" : the one found by tools)
	Parallel int
	Progress func(done, total int)
	// CheckSpots are the stretches (seconds) the end-to-end check measures.
	CheckSpots []float64
	Score      ScoreFunc
}

// FinalResult is what the final encode made.
type FinalResult struct {
	Output string
	Checks []SpotCheck
}

// RunFinal encodes the film from tuning.json's chosen preset: chunks per
// scene with the scene's denoise filter, joined with the film's other
// streams, the film grain written in, then the end-to-end check. fps and
// frames are the source's. denoisers resolves a choice to its filter.
func RunFinal(ctx context.Context, src, dir, out string, fps float64, frames int,
	res *TuningResult, denoisers []Denoiser, fd FinalDeps) (*FinalResult, error) {
	if denoisers == nil {
		denoisers = DefaultDenoisers
	}
	var plan *PresetPlan
	for i := range res.Plans {
		if res.Plans[i].Name == res.Chosen {
			plan = &res.Plans[i]
		}
	}
	if plan == nil {
		return nil, fmt.Errorf("the chosen preset %q is not in the plans", res.Chosen)
	}
	crf := map[int]int{}
	for _, s := range plan.Scenes {
		crf[s.Scene] = s.CRF
	}
	filters := map[int]string{}
	for _, d := range res.Decisions {
		if d.Denoise.Denoiser == "" {
			continue
		}
		found := false
		for _, dn := range denoisers {
			if dn.Name == d.Denoise.Denoiser {
				filters[d.Scene] = dn.Filter(d.Denoise.Setting)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("scene %d: unknown denoiser %q", d.Scene, d.Denoise.Denoiser)
		}
	}
	enc := fd.Encode
	if enc == nil {
		enc = SvtAv1App("", 6, nil)
	}
	work := filepath.Join(dir, "final")
	chunks, err := EncodeChunks(ctx, FinalSpec{Src: src, WorkDir: work, FPS: fps, Frames: frames, Scenes: res.Scenes,
		CRF: crf, Filter: filters, Encode: enc, Parallel: fd.Parallel, Progress: fd.Progress})
	if err != nil {
		return nil, err
	}
	if err := JoinChunks(ctx, chunks, src, out); err != nil {
		return nil, err
	}
	if res.FilmGrain != "" {
		gs := fd.Grav1
		if gs == "" {
			if gs, err = tools.Grav1synth(); err != nil {
				return nil, fmt.Errorf("film grain: %w", err)
			}
		}
		if err := WriteFilmGrain(ctx, gs, out, res.FilmGrain); err != nil {
			return nil, err
		}
	}
	result := &FinalResult{Output: out}
	if len(fd.CheckSpots) > 0 {
		if result.Checks, err = EndToEndCheck(ctx, src, out, filepath.Join(dir, "check"), fd.CheckSpots, 4, fd.Score); err != nil {
			return result, fmt.Errorf("end-to-end check: %w", err)
		}
	}
	return result, nil
}

// NewScorer is the score the sweeps and the final check use: every metric
// (VMAF, CAMBI, XPSNR, softness, detail loss) and ColorVideoVDP when python
// has torch and pycvvdp (MKVAUTO_CVVDP_PYTHON, MKVAUTO_CVVDP_FRAMES). What
// cannot be scored is said once through warn and left out of the fit.
func NewScorer(ctx context.Context, warn func(msg string)) ScoreFunc {
	var cv *CVVDP
	c := CVVDP{}
	if n := os.Getenv("MKVAUTO_CVVDP_FRAMES"); n != "" {
		fmt.Sscan(n, &c.MaxFrames)
	}
	if err := c.Check(ctx); err != nil {
		warn(fmt.Sprintf("ColorVideoVDP not scored: %v", err))
	} else {
		cv = &c
	}
	missing := map[string]bool{}
	var mu sync.Mutex
	return FullScore(cv, func(m string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if !missing[m] {
			missing[m] = true
			warn(fmt.Sprintf("%s not scored: %v", m, err))
		}
	})
}

// RealOptions are the settings of the real steps (NewTuneDeps).
type RealOptions struct {
	Src       string
	Meter     NoiseMeter // nil: PythonMeter{}
	Denoise   DenoiseOptions
	Grain     GrainOptions
	Preset    int       // SVT-AV1 preset of the sweeps (default 8)
	CRFs      []float64 // the coarse sweep's CRFs (default 18 to 46 in steps of 4)
	Score     ScoreFunc // nil: VMAFScore
	Ask       func(ctx context.Context, plans []PresetPlan) (string, error)
	Progress  func(step string)
	NoClips   bool
	Denoisers []Denoiser
}

// NewTuneDeps wires the real steps: the scene pass (#124), the denoise search
// (#125), the encoder sweeps (#126) and the grain pass (#127). Work folders
// for the steps are made under the run's folder.
func NewTuneDeps(o RealOptions) TuneDeps {
	if o.Meter == nil {
		o.Meter = PythonMeter{}
	}
	if o.Preset == 0 {
		o.Preset = 8
	}
	if len(o.CRFs) == 0 {
		o.CRFs = []float64{18, 22, 26, 30, 34, 38, 42, 46}
	}
	if o.Score == nil {
		o.Score = VMAFScore
	}
	work := func(dir, name string) string { return filepath.Join(dir, "work", name) }
	var dir string
	dn := func(sub string) DenoiseOptions {
		d := o.Denoise
		d.Meter, d.WorkDir = o.Meter, work(dir, sub)
		if o.Denoisers != nil {
			d.Denoisers = o.Denoisers
		}
		return d
	}
	// dnOwn is dn with a work folder of its own, for searches side by side.
	dnOwn := func(sub string) (DenoiseOptions, error) {
		d := dn(sub)
		if err := os.MkdirAll(filepath.Dir(d.WorkDir), 0o755); err != nil {
			return d, err
		}
		var err error
		d.WorkDir, err = os.MkdirTemp(filepath.Dir(d.WorkDir), sub+"-")
		return d, err
	}
	grain := func(sub string) GrainOptions {
		g := o.Grain
		g.WorkDir = work(dir, sub)
		return g
	}
	return TuneDeps{
		Progress: o.Progress,
		Ask:      o.Ask,
		Scenes: func(ctx context.Context, d string) (*ScenePass, error) {
			dir = d
			return PassScenes(ctx, o.Src, d, ScenePassOptions{NoClips: o.NoClips})
		},
		Denoise: func(ctx context.Context, clip string) (DenoiseChoice, error) {
			opt, err := dnOwn("denoise")
			if err != nil {
				return DenoiseChoice{}, err
			}
			defer os.RemoveAll(opt.WorkDir)
			return TuneDenoise(ctx, clip, opt)
		},
		Members: func(ctx context.Context, c DenoiseChoice, clips []string) ([]int, error) {
			opt, err := dnOwn("denoise-members")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(opt.WorkDir)
			failed, err := CheckMembers(ctx, c, clips, opt)
			var idx []int
			for _, f := range failed {
				for i, c := range clips {
					if c == f {
						idx = append(idx, i)
					}
				}
			}
			return idx, err
		},
		Apply: func(ctx context.Context, c DenoiseChoice, in, out string) error {
			if c.Denoiser == "" {
				return copyFile(in, out)
			}
			denoisers := o.Denoisers
			if denoisers == nil {
				denoisers = DefaultDenoisers
			}
			for _, d := range denoisers {
				if d.Name == c.Denoiser {
					return denoiseClip(ctx, in, out, d.Filter(c.Setting))
				}
			}
			return fmt.Errorf("unknown denoiser %q", c.Denoiser)
		},
		Sweep: func(ctx context.Context, group int, clips []string) (GroupSweep, error) {
			r := SweepRunner{Score: o.Score, WorkDir: work(dir, fmt.Sprintf("sweep-%d", group))}
			defer os.RemoveAll(r.WorkDir)
			lo, hi := o.CRFs[0], o.CRFs[0]
			for _, c := range o.CRFs {
				lo, hi = min(lo, c), max(hi, c)
			}
			return r.AdaptiveSweep(ctx, group, clips, EncodeParams{Preset: o.Preset}, o.CRFs, DefaultMetrics, lo, hi)
		},
		Grain: func(ctx context.Context, raw, den string) (SceneGrain, error) {
			opt := grain("grain")
			defer os.RemoveAll(opt.WorkDir)
			return TuneSceneGrain(ctx, raw, den, opt)
		},
		GrainMembers: func(ctx context.Context, sg SceneGrain, m []GrainClip) ([]int, error) {
			opt := grain("grain-members")
			defer os.RemoveAll(opt.WorkDir)
			return CheckGrainMembers(ctx, sg, m, 0, opt)
		},
	}
}

func copyFile(in, out string) error {
	b, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	return os.WriteFile(out, b, 0o644)
}

// TuneFilm is the frame rate and frame count of a film's first video
// stream, from its container (no decoding): what RunFinal needs.
func TuneFilm(ctx context.Context, path string) (fps float64, frames int, err error) {
	a, err := probe(ctx, path)
	if err != nil {
		return 0, 0, err
	}
	if a.FPS <= 0 || a.Duration <= 0 {
		return 0, 0, fmt.Errorf("%s: no frame rate or duration", path)
	}
	return a.FPS, int(a.Duration*a.FPS + 0.5), nil
}

// LoadTuning reads the result RunTuning saved in dir (tuning.json); an
// error means there is none (or it is damaged) and the film is tuned again.
func LoadTuning(dir string) (*TuningResult, error) {
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		return nil, err
	}
	var r TuningResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("tuning.json: %w", err)
	}
	if r.Chosen == "" || len(r.Scenes) == 0 {
		return nil, errors.New("tuning.json is incomplete")
	}
	return &r, nil
}

// CheckSpots are three stretches of a film (at 20%, 50% and 80%) for the
// end-to-end check.
func CheckSpots(duration float64) []float64 {
	return []float64{duration * 0.2, duration * 0.5, duration * 0.8}
}

// BytesText and TimeText are sizes and times for people (logs, dialogs).
func BytesText(b float64) string      { return bytesText(b) }
func TimeText(d time.Duration) string { return timeText(d) }
