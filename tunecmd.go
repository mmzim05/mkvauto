package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/profile"
)

// runTune runs "mkvauto tune [-preset P] [-stage S] [-out FILE] SRC DIR": the
// tuning run (#121, phases 1 to 4) and the final encode of one film outside
// the app's queue, for developing the tuner. DIR keeps the work (scenes,
// clips, tuning.json, reports); the encode goes to -out (default DIR/final.mkv).
// -stage tune stops after tuning, final needs the DIR of an earlier tune.
// Every metric is scored, ColorVideoVDP too when its Python is there
// (MKVAUTO_CVVDP_PYTHON, MKVAUTO_CVVDP_FRAMES).
func runTune(args []string) error {
	fs := flag.NewFlagSet("tune", flag.ContinueOnError)
	preset := fs.String("preset", "balanced", "quality, balanced or saver")
	stage := fs.String("stage", "all", "tune, final, all, plan (new plans from the saved sweeps) or grain (only the grain of each group, into its checkpoint)")
	out := fs.String("out", "", "final encode (default DIR/final.mkv)")
	parallel := fs.Bool("parallel", false, "grain pass beside the encoder sweeps")
	jobs := fs.Int("jobs", max(1, runtime.NumCPU()/6), "groups or scenes handled side by side in each phase")
	finalJobs := fs.Int("final-jobs", max(2, runtime.NumCPU()/4), "scenes the final encode makes side by side (each runs an encoder and a decoder)")
	floors := fs.String("floors", "", "metric floors for the plans, name=value,... (e.g. cvvdp=8.5,vmaf_mean=88): replaces the defaults")
	denoisers := fs.String("denoisers", "", "the denoiser candidates by name (e.g. hqdn3d,nlmeans_vulkan), to match another machine's folder; default: this machine's")
	subset := fs.String("subset", "", "subset.json (a {\"groups\": [...]} file): tune only these groups, no final encode")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var planOpt profile.PlanOptions
	if *floors != "" {
		m, err := profile.FloorsFrom(*floors)
		if err != nil {
			return err
		}
		planOpt.Metrics = m
	}
	var only []int
	if *subset != "" {
		b, err := os.ReadFile(*subset)
		if err != nil {
			return err
		}
		var sj struct {
			Groups []int `json:"groups"`
		}
		if err := json.Unmarshal(b, &sj); err != nil || len(sj.Groups) == 0 {
			return fmt.Errorf("%s: want {\"groups\": [ids]}: %v", *subset, err)
		}
		only = sj.Groups
		if *stage != "tune" && *stage != "grain" {
			return fmt.Errorf("-subset needs -stage tune: the estimates and a final encode would be of the subset only")
		}
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: mkvauto tune [-preset P] [-stage tune|final|all] [-out FILE] SRC DIR")
	}
	src, dir := fs.Arg(0), fs.Arg(1)
	if *out == "" {
		*out = filepath.Join(dir, "final.mkv")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	started := time.Now()
	say := func(f string, a ...interface{}) {
		fmt.Printf("[%s] %s\n", time.Since(started).Round(time.Second), fmt.Sprintf(f, a...))
	}
	score := profile.NewScorer(ctx, func(msg string) { say("%s", msg) })
	var cands []profile.Denoiser
	if *denoisers != "" {
		for _, name := range strings.Split(*denoisers, ",") {
			d, ok := profile.DenoiserNamed(strings.TrimSpace(name))
			if !ok {
				return fmt.Errorf("-denoisers: no denoiser %q", name)
			}
			cands = append(cands, d)
		}
	}
	if *stage == "tune" || *stage == "all" || *stage == "grain" {
		set := profile.TuneSettings{Preset: *preset, ParallelWithEncoder: *parallel, Jobs: *jobs, Only: only, Plan: planOpt,
			GrainOnly: *stage == "grain", ReportDir: filepath.Join(dir, "reports"), Title: filepath.Base(src)}
		deps := profile.NewTuneDeps(profile.RealOptions{Src: src, Score: score, Denoisers: cands,
			Grain:    profile.GrainOptions{Lossless: true, Seconds: 4},
			Progress: func(s string) { say("tuning: %s", s) }})
		res, err := profile.RunTuning(ctx, dir, set, deps)
		if err != nil {
			return fmt.Errorf("tuning: %w", err)
		}
		for _, n := range res.Notes {
			say("  - %s", n)
		}
		for _, pl := range res.Plans {
			say("preset %s: about %s, %s", pl.Name, profile.BytesText(pl.EstBytes), profile.TimeText(pl.EstTime))
		}
	}
	if *stage == "plan" { // new plans from the saved sweeps (other floors), printed, nothing written
		res, err := profile.LoadTuning(dir)
		if err != nil {
			return err
		}
		plans, err := profile.PlanPresets(res.Scenes, res.Sweeps, planOpt)
		if err != nil {
			return err
		}
		for _, pl := range plans {
			crf := map[int]int{}
			for _, sc := range pl.Scenes {
				crf[sc.Group] = sc.CRF
			}
			say("preset %s: about %s, %s; CRF by group %v", pl.Name, profile.BytesText(pl.EstBytes), profile.TimeText(pl.EstTime), crf)
		}
	}
	if *stage == "final" || *stage == "all" {
		res, err := profile.LoadTuning(dir)
		if err != nil {
			return err
		}
		fps, frames, err := profile.TuneFilm(ctx, src)
		if err != nil {
			return err
		}
		fd := profile.FinalDeps{Parallel: *finalJobs, CheckSpots: profile.CheckSpots(float64(frames) / fps), Score: score,
			Progress: func(done, total int) { say("encoding scenes %d of %d", done, total) },
			Note:     func(n string) { say("%s", n) }}
		r, err := profile.RunFinal(ctx, src, dir, *out, fps, frames, res, nil, fd)
		if r != nil {
			for _, ck := range r.Checks {
				say("check at %.0f s: %v, grain %.0f%% of the original", ck.At, ck.Scores, ck.GrainRatio*100)
			}
		}
		if err != nil {
			return fmt.Errorf("final encode: %w", err)
		}
		if st, e := os.Stat(*out); e == nil {
			say("final %s: %s", *out, profile.BytesText(float64(st.Size())))
		}
	}
	return nil
}
