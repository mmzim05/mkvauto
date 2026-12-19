package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/profile"
)

// runClips runs "mkvauto clips save FILE..." (keep test clips of raw rips)
// and "mkvauto clips tune [CLIP...]" (run the profile selector and an
// encode on each saved clip and print how close the encode is to it, so a
// change to the selector shows on every film worked on so far, not one).
// MKVAUTO_CLIPS sets the clips folder, MKVAUTO_HANDBRAKE the HandBrakeCLI.
func runClips(args []string) error {
	useConfiguredClipsDir()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch args[0] {
	case "save":
		for _, file := range args[1:] {
			dst := profile.ClipsPath(file)
			saved, err := profile.SaveClips(ctx, file, dst, "", func(float64) {})
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if saved {
				fmt.Println("saved", dst)
			} else {
				fmt.Println("kept ", dst, "(exists)")
			}
		}
		return nil
	case "crop":
		// mkvauto clips crop CLIP...: the black bars DetectCrop would cut.
		for _, file := range args[1:] {
			a, err := profile.Analyze(ctx, file, profile.Hints{Clip: true})
			if err != nil {
				return err
			}
			crop, why, err := profile.DetectCrop(ctx, file, a.Duration, a.Width, a.Height)
			if err != nil {
				return err
			}
			fmt.Printf("%s: %dx%d, crop %+v\n  %s\n", filepath.Base(file), a.Width, a.Height, crop, why)
		}
		return nil
	case "curve":
		// mkvauto clips curve CLIP [RAW]: the trial scores at a run of CRFs
		// (the selector's start -4 to +14), to read where each floor and each
		// saving goal lies. RAW (when it still exists) makes the saving that
		// of the whole encode against the whole raw.
		if len(args) < 2 {
			return fmt.Errorf("usage: mkvauto clips curve CLIP [RAW]")
		}
		raw := ""
		if len(args) > 2 {
			raw = args[2]
		}
		return curveClip(ctx, args[1], raw)
	case "manifest":
		// mkvauto clips manifest CLIPS RAW [CATEGORY]: write the manifest
		// of clips saved before manifests existed, from the raw they came
		// from.
		if len(args) < 3 {
			return fmt.Errorf("usage: mkvauto clips manifest CLIPS RAW [CATEGORY]")
		}
		category := ""
		if len(args) > 3 {
			category = args[3]
		}
		return profile.WriteManifest(ctx, args[1], args[2], category)
	case "detail":
		// mkvauto clips detail SOURCE ENCODE: the detail the encode lost,
		// on every 12th frame (frames paired by position).
		if len(args) != 3 {
			return fmt.Errorf("usage: mkvauto clips detail SOURCE ENCODE")
		}
		loss, err := profile.DetailLoss(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Printf("detail lost: %.3f\n", loss)
		return nil
	case "warm":
		// mkvauto clips warm: how near each film's final CRF the warm start
		// (predicted from the other films) gets, against the rules' start.
		table, err := profile.Warm()
		if err != nil {
			return err
		}
		if len(table.Films) == 0 {
			fmt.Println("no films in the warm start table yet: run clips tune --update first")
			return nil
		}
		fmt.Println("film\tfinal CRF\tpredicted\terror warm\terror cold\twarm?")
		var warm, cold float64
		for _, p := range table.LeaveOneOut() {
			fmt.Printf("%s\t%g\t%g\t%.1f\t%.1f\t%v\n", p.Film, p.Final, p.Predicted, p.WarmError, p.ColdError, p.Warm)
			warm, cold = warm+p.WarmError, cold+p.ColdError
		}
		n := float64(len(table.Films))
		fmt.Printf("mean error: warm %.2f CRF, cold %.2f CRF over %d films\n", warm/n, cold/n, len(table.Films))
		return nil
	case "tune":
		return tuneClips(ctx, args[1:])
	}
	return fmt.Errorf("usage: mkvauto clips save FILE... | tune [CLIP...] | manifest CLIPS RAW [CATEGORY]")
}

// tuneClips is "clips tune [--check | --update REASON] [CLIP...]": it
// tunes every clips file and prints the results. --check compares them with
// the baseline (internal/profile/testdata/baseline.json) and fails on a
// regression; --update writes them as the new baseline, with the reason,
// which goes into docs/tuning-history.md too.
func tuneClips(ctx context.Context, args []string) error {
	check, reason := false, ""
	var files []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--check":
			check = true
		case "--update":
			if i+1 >= len(args) {
				return fmt.Errorf("--update needs the reason the baseline changes")
			}
			i++
			reason = args[i]
		default:
			files = append(files, args[i])
		}
	}
	if reason != "" {
		// A baseline is written from searches that start where the rules do,
		// not from a prediction made from the baseline's own films.
		os.Setenv("MKVAUTO_COLD_START", "1")
	}
	if len(files) == 0 {
		files, _ = filepath.Glob(filepath.Join(profile.ClipsDir(), "*.mkv"))
	}
	if len(files) == 0 {
		fmt.Printf("no clips in %s: nothing to tune\n", profile.ClipsDir())
		if check {
			return nil // like CI: no clips, no check
		}
		return fmt.Errorf("no clips in %s", profile.ClipsDir())
	}
	results := map[string]profile.FilmResult{}
	for _, file := range files {
		result, err := tuneClip(ctx, file)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		results[strings.TrimSuffix(filepath.Base(file), ".mkv")] = result
	}
	return judgeBaseline(results, check, reason)
}

// judgeBaseline compares or rewrites the baseline as asked.
func judgeBaseline(results map[string]profile.FilmResult, check bool, reason string) error {
	root, err := repoRoot()
	if err != nil {
		if check || reason != "" {
			return err
		}
		return nil
	}
	path := filepath.Join(root, profile.BaselineFile)
	if reason != "" {
		if err := profile.SaveBaseline(path, results, reason); err != nil {
			return err
		}
		outcomes := map[string]profile.Outcome{}
		for film, r := range results {
			if r.Outcome != nil {
				outcomes[film] = *r.Outcome
			}
		}
		if err := profile.SaveWarmTable(filepath.Join(root, profile.WarmStartFile), outcomes); err != nil {
			return err
		}
		fmt.Printf("baseline written to %s and the warm start table to %s; add its entry to docs/tuning-history.md: %s\n",
			path, profile.WarmStartFile, reason)
		return nil
	}
	if !check {
		return nil
	}
	old, err := profile.LoadBaseline(path)
	if err != nil {
		return err
	}
	if old == nil {
		return fmt.Errorf("no baseline at %s: run clips tune --update REASON first", path)
	}
	problems := profile.CheckBaseline(old, results, profile.DefaultTolerances, profile.Thresholds{})
	for _, problem := range problems {
		fmt.Println("REGRESSION", problem)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d regressions against the baseline of %s (%s)", len(problems), old.Updated, old.Reason)
	}
	fmt.Printf("no regression against the baseline of %s (%s)\n", old.Updated, old.Reason)
	return nil
}

// repoRoot is the folder of the git checkout the program runs in.
func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("the baseline lives in the git checkout: run this inside it: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// clipHints are what is known of a film from outside its clips: an
// animation by the manifest's category.
func clipHints(file string) profile.Hints {
	hints := profile.Hints{}
	if m, _ := profile.LoadManifest(file); m != nil &&
		strings.Contains(strings.ToLower(m.Category), "animation") {
		hints.Genres = []string{"Animation"}
	}
	return hints
}

// tuneClip selects settings for a clips file as for a movie, encodes it
// with them and prints the settings and the report's summary.
func tuneClip(ctx context.Context, file string) (profile.FilmResult, error) {
	handbrake := os.Getenv("MKVAUTO_HANDBRAKE")
	if handbrake == "" {
		handbrake = "HandBrakeCLI"
	}
	start := time.Now()
	a, err := profile.Analyze(ctx, file, clipHints(file))
	if err != nil {
		return profile.FilmResult{}, err
	}
	s := profile.Select(a)
	base := s.Quality
	if err := profile.MatchDetail(ctx, handbrake, file, a, &s, profile.Tuning{},
		func(string, float64) {}); err != nil {
		s.Reasons = append(s.Reasons, "detail matching failed ("+err.Error()+")")
	}
	if err := profile.MatchGrain(ctx, handbrake, file, a, profile.Tuning{}, &s,
		func(string, float64) {}); err != nil {
		s.Reasons = append(s.Reasons, "grain matching failed ("+err.Error()+")")
	}
	out := strings.TrimSuffix(file, ".mkv") + ".tuned.mkv"
	defer os.Remove(out)
	whole, drop, err := evenClip(ctx, file)
	if err != nil {
		return profile.FilmResult{}, err
	}
	defer drop()
	args := append([]string{"-i", whole, "-o", out}, s.Args(nil, nil, nil)...)
	if output, err := exec.CommandContext(ctx, handbrake, args...).CombinedOutput(); err != nil {
		return profile.FilmResult{}, fmt.Errorf("encode: %w: %s", err, tail(string(output)))
	}
	if err := s.ApplyGrainTable(ctx, out, func(float64) {}); err != nil {
		return profile.FilmResult{}, err
	}
	work, err := os.MkdirTemp("", "mkvauto-tune-")
	if err != nil {
		return profile.FilmResult{}, err
	}
	defer os.RemoveAll(work)
	text, quality, err := profile.Report(ctx, whole, out, work, &s, func(float64) {})
	if err != nil {
		return profile.FilmResult{}, err
	}
	fmt.Printf("== %s (%.0fs)\n", filepath.Base(file), time.Since(start).Seconds())
	_, summary, _ := strings.Cut(text, "Summary:")
	header, _, _ := strings.Cut(text, "\nWhy:")
	_, header, _ = strings.Cut(header, "\n")
	fmt.Printf("%s\nSummary:%s\n", strings.TrimSpace(header), summary)
	for _, reason := range s.Reasons {
		if strings.HasPrefix(reason, "encoder tuning of the CRF") || strings.HasPrefix(reason, "avoided CRF") {
			fmt.Println("-", reason)
		}
	}
	rawInfo, _ := os.Stat(file)
	encInfo, _ := os.Stat(out)
	result := profile.ResultOf(&s, quality)
	result.Outcome = &profile.Outcome{Features: profile.FeaturesOf(a), BaseCRF: base,
		CRF: s.Quality, Trials: result.Trials}
	if rawInfo != nil && encInfo != nil && rawInfo.Size() > 0 {
		result.SizePercent = 100 * float64(encInfo.Size()) / float64(rawInfo.Size())
	}
	return result, nil
}

// evenClip copies a clips file with the picture re-stamped at the film's
// frame rate (lossless FFV1, everything else copied). The sections of a clips
// file are cut from different places of the film, so its time stamps start a
// frame late and jump at every join; an encode of it is stamped evenly, and
// the report, which pairs frames by number after seeking by time, would
// compare neighbouring frames (VMAF 30 to 66 on a clean encode). The copy is
// what the final encode and the report use; the trial encodes of the search
// compare clips with clips and are not affected.
func evenClip(ctx context.Context, file string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "mkvauto-even-")
	if err != nil {
		return "", func() {}, err
	}
	drop := func() { os.RemoveAll(dir) }
	out := filepath.Join(dir, filepath.Base(file))
	output, err := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-v", "error", "-i", file,
		"-map", "0", "-c", "copy", "-c:v", "ffv1", "-level", "3", "-vf", "setpts=N/FRAME_RATE/TB",
		"-fps_mode", "passthrough", out).CombinedOutput()
	if err != nil {
		drop()
		return "", func() {}, fmt.Errorf("even out the clip's time stamps: %w: %s", err, tail(string(output)))
	}
	return out, drop, nil
}

func tail(s string) string {
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

// useConfiguredClipsDir points the clips folder at the clips_dir setting
// (an environment variable still wins, profile.ClipsDir).
func useConfiguredClipsDir() {
	path, err := configFile()
	if err != nil {
		return
	}
	if cfg, err := config.Load(path); err == nil {
		profile.SetClipsDir(cfg.ClipsDir)
	}
}

// curveClip prints the CRF curve of a clips file (see Curve).
func curveClip(ctx context.Context, file, raw string) error {
	handbrake := os.Getenv("MKVAUTO_HANDBRAKE")
	if handbrake == "" {
		handbrake = "HandBrakeCLI"
	}
	hints := profile.Hints{}
	if m, _ := profile.LoadManifest(file); m != nil &&
		strings.Contains(strings.ToLower(m.Category), "animation") {
		hints.Genres = []string{"Animation"}
	}
	a, err := profile.Analyze(ctx, file, hints)
	if err != nil {
		return err
	}
	s := profile.Select(a)
	var sizes *profile.RawSizes
	if raw != "" {
		if sizes, err = profile.RawSizesOf(ctx, raw); err != nil {
			return err
		}
	}
	var crfs []float64
	for crf := s.Quality - 4; crf <= s.Quality+14; crf += 2 {
		crfs = append(crfs, crf)
	}
	points, err := profile.Curve(ctx, handbrake, file, a, &s, profile.Tuning{}, crfs, sizes,
		func(string, float64) {})
	if err != nil {
		return err
	}
	fmt.Printf("== %s: %s, base CRF %g\n", filepath.Base(file), s.Class, s.Quality)
	fmt.Println("CRF\tscore\tbinding\tdetail%\tsoft%\tvmaf\tlow1\txpsnr\tcambi(src)\tsaving%")
	for _, p := range points {
		m := p.Measures
		fmt.Printf("%g\t%.2f\t%s\t%.1f\t%.1f\t%.1f\t%.1f\t%.1f\t%.2f(%.2f)\t%.0f\n", p.CRF, p.Score,
			p.Binding, 100*m.Detail, 100*m.Softness, m.VMAF, m.Low, m.XPSNR, m.Cambi, m.SourceCambi, p.Saving)
	}
	return nil
}
