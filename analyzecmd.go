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
// the encoder settings the profile selector would choose. Set
// MKVAUTO_GENRES (e.g. "Animation,Family") to add what TMDB would know.
func runAnalyze(files []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hints := profile.Hints{}
	if g := os.Getenv("MKVAUTO_GENRES"); g != "" {
		hints.Genres = strings.Split(g, ",")
	}
	for _, file := range files {
		start := time.Now()
		a, err := profile.Analyze(ctx, file, hints)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		s := profile.Select(a)
		fmt.Printf("%s\n  class: %s  (%.0fs)\n", file, s.Class, time.Since(start).Seconds())
		data, _ := json.MarshalIndent(a, "  ", "  ")
		fmt.Printf("  measured: %s\n  HandBrake: %s\n", data, strings.Join(s.Args(nil, nil), " "))
		for _, reason := range s.Reasons {
			fmt.Printf("  - %s\n", reason)
		}
	}
	return nil
}
