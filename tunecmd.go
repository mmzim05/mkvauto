package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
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
	stage := fs.String("stage", "all", "tune, final or all")
	out := fs.String("out", "", "final encode (default DIR/final.mkv)")
	parallel := fs.Bool("parallel", false, "grain pass beside the encoder sweeps")
	jobs := fs.Int("denoise-jobs", max(1, runtime.NumCPU()/6), "groups whose denoise search runs side by side")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: mkvauto tune [-preset P] [-stage tune|final|all] [-out FILE] SRC DIR")
	}
	src, dir := fs.Arg(0), fs.Arg(1)
	if *out == "" {
		*out = filepath.Join(dir, "final.mkv")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	started := time.Now()
	say := func(f string, a ...interface{}) {
		fmt.Printf("[%s] %s\n", time.Since(started).Round(time.Second), fmt.Sprintf(f, a...))
	}
	var cv *profile.CVVDP
	c := profile.CVVDP{}
	if n := os.Getenv("MKVAUTO_CVVDP_FRAMES"); n != "" {
		fmt.Sscan(n, &c.MaxFrames)
	}
	if err := c.Check(ctx); err != nil {
		say("ColorVideoVDP not scored: %v", err)
	} else {
		cv = &c
	}
	missing := map[string]bool{}
	score := profile.FullScore(cv, func(m string, err error) {
		if !missing[m] {
			missing[m] = true
			say("%s not scored: %v", m, err)
		}
	})
	if *stage == "tune" || *stage == "all" {
		set := profile.TuneSettings{Preset: *preset, ParallelWithEncoder: *parallel, DenoiseJobs: *jobs,
			ReportDir: filepath.Join(dir, "reports"), Title: filepath.Base(src)}
		deps := profile.NewTuneDeps(profile.RealOptions{Src: src, Score: score,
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
	if *stage == "final" || *stage == "all" {
		res, err := profile.LoadTuning(dir)
		if err != nil {
			return err
		}
		fps, frames, err := profile.TuneFilm(ctx, src)
		if err != nil {
			return err
		}
		fd := profile.FinalDeps{Parallel: 2, CheckSpots: profile.CheckSpots(float64(frames) / fps), Score: score,
			Progress: func(done, total int) { say("encoding scenes %d of %d", done, total) }}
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
