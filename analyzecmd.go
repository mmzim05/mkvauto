package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/profile"
)

// runAnalyze runs "mkvauto analyze FILE...": classify each movie and show
// the encoder settings the profile selector would choose, including the
// grain synthesis level matched by trial encodes. Set MKVAUTO_GENRES (e.g.
// "Animation,Family") to add what TMDB would know, MKVAUTO_HANDBRAKE
// for a HandBrakeCLI that is not on the PATH, MKVAUTO_NO_OCR=1 to skip
// reading the subtitles into text, and MKVAUTO_SETTINGS_OUT to save each
// file's settings as JSON (grain table included) at that path plus the
// file's position (1, 2, ...) and ".json", with its HandBrake arguments
// beside it in ".args", to encode test clips with.
func runAnalyze(files []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hints := profile.Hints{ReadSubtitles: os.Getenv("MKVAUTO_NO_OCR") == ""}
	if g := os.Getenv("MKVAUTO_GENRES"); g != "" {
		hints.Genres = strings.Split(g, ",")
	}
	handbrake := os.Getenv("MKVAUTO_HANDBRAKE")
	if handbrake == "" {
		handbrake = "HandBrakeCLI"
	}
	for index, file := range files {
		start := time.Now()
		a, err := profile.Analyze(ctx, file, hints)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s := profile.Select(a)
		progress := func(step string, done float64) {
			fmt.Fprintf(os.Stderr, "  ... %s (%.0f%%)\n", step, done*100)
		}
		if err := profile.MatchDetail(ctx, handbrake, file, a, &s, profile.Tuning{}, progress); err != nil {
			s.Reasons = append(s.Reasons, "detail matching failed ("+err.Error()+"); base quality kept")
		}
		if err := profile.MatchGrain(ctx, handbrake, file, a, profile.Tuning{}, &s, progress); err != nil {
			s.Reasons = append(s.Reasons, "grain matching failed ("+err.Error()+"); estimate kept")
		}
		fmt.Printf("%s\n  class: %s  (%.0fs)\n", file, s.Class, time.Since(start).Seconds())
		data, _ := json.MarshalIndent(a, "  ", "  ")
		fmt.Printf("  measured: %s\n  HandBrake: %s\n", data, strings.Join(s.Args(nil, nil, nil), " "))
		for _, reason := range s.Reasons {
			fmt.Printf("  - %s\n", reason)
		}
		if out := os.Getenv("MKVAUTO_SETTINGS_OUT"); out != "" {
			data, err := json.MarshalIndent(s, "", "  ")
			if err != nil {
				return err
			}
			path := fmt.Sprintf("%s%d.json", out, index+1)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return err
			}
			args := strings.Join(s.Args(nil, nil, nil), " ")
			if err := os.WriteFile(strings.TrimSuffix(path, ".json")+".args",
				[]byte(args), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}
