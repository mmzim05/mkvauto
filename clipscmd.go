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
	case "tune":
		files := args[1:]
		if len(files) == 0 {
			files, _ = filepath.Glob(filepath.Join(profile.ClipsDir(), "*.mkv"))
		}
		if len(files) == 0 {
			return fmt.Errorf("no clips in %s", profile.ClipsDir())
		}
		for _, file := range files {
			if err := tuneClip(ctx, file); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		}
		return nil
	}
	return fmt.Errorf("usage: mkvauto clips save FILE... | tune [CLIP...] | manifest CLIPS RAW [CATEGORY]")
}

// tuneClip selects settings for a clips file as for a movie, encodes it
// with them and prints the settings and the report's summary.
func tuneClip(ctx context.Context, file string) error {
	handbrake := os.Getenv("MKVAUTO_HANDBRAKE")
	if handbrake == "" {
		handbrake = "HandBrakeCLI"
	}
	start := time.Now()
	a, err := profile.Analyze(ctx, file, profile.Hints{})
	if err != nil {
		return err
	}
	s := profile.Select(a)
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
	args := append([]string{"-i", file, "-o", out}, s.Args(nil, nil, nil)...)
	if output, err := exec.CommandContext(ctx, handbrake, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("encode: %w: %s", err, tail(string(output)))
	}
	if err := s.ApplyGrainTable(ctx, out, func(float64) {}); err != nil {
		return err
	}
	text, _, err := profile.Report(ctx, file, out, filepath.Dir(file), &s, func(float64) {})
	if err != nil {
		return err
	}
	fmt.Printf("== %s (%.0fs)\n", filepath.Base(file), time.Since(start).Seconds())
	_, summary, _ := strings.Cut(text, "Summary:")
	header, _, _ := strings.Cut(text, "\nWhy:")
	_, header, _ = strings.Cut(header, "\n")
	fmt.Printf("%s\nSummary:%s\n", strings.TrimSpace(header), summary)
	return nil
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
