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
// for a HandBrakeCLI that is not on the PATH, and MKVAUTO_NO_OCR=1 to
// skip reading the subtitles into text.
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
	for _, file := range files {
		start := time.Now()
		a, err := profile.Analyze(ctx, file, hints)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s := profile.Select(a)
		progress := func(step string, done float64) {
			fmt.Fprintf(os.Stderr, "  ... %s (%.0f%%)\n", step, done*100)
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
	}
	return nil
}
