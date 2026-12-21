package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"

	"github.com/mmzim/mkvauto/internal/profile"
)

// runSweep runs "mkvauto sweep DIR CLIP...": the encoder CRF sweep (#126) of
// the clips as one group, every metric scored (ColorVideoVDP when
// MKVAUTO_CVVDP_PYTHON or the tuning Python has torch and pycvvdp; its
// frame limit is MKVAUTO_CVVDP_FRAMES, default every frame), coarse CRFs
// then single steps around each preset's pick. Prints the points and the
// CRF each preset takes, and writes DIR/sweep.json.
func runSweep(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: mkvauto sweep DIR CLIP...")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, clips := args[0], args[1:]
	var cv *profile.CVVDP
	c := profile.CVVDP{}
	if n := os.Getenv("MKVAUTO_CVVDP_FRAMES"); n != "" {
		fmt.Sscan(n, &c.MaxFrames)
	}
	if err := c.Check(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "ColorVideoVDP not scored: %v\n", err)
	} else {
		cv = &c
	}
	missing := map[string]bool{}
	score := profile.FullScore(cv, func(m string, err error) {
		if !missing[m] {
			missing[m] = true
			fmt.Fprintf(os.Stderr, "%s not scored: %v\n", m, err)
		}
	})
	r := profile.SweepRunner{Score: score, WorkDir: dir + "/work"}
	defer os.RemoveAll(r.WorkDir)
	sw, err := r.AdaptiveSweep(ctx, 1, clips, profile.EncodeParams{Preset: 8},
		[]float64{18, 22, 26, 30, 34, 38, 42, 46}, profile.DefaultMetrics, 10, 63)
	if err != nil {
		return err
	}
	var names []string
	for _, m := range profile.DefaultMetrics {
		names = append(names, m.Name)
	}
	sort.Strings(names)
	fmt.Printf("%4s %9s %s\n", "CRF", "kB/s", strings.Join(names, " "))
	for _, p := range sw.Points {
		fmt.Printf("%4.0f %9.0f", p.CRF, p.BytesPerSecond/1000)
		for _, n := range names {
			fmt.Printf(" %s=%.3f", n, p.Scores[n])
		}
		fmt.Println()
	}
	for _, ps := range profile.PresetSlope {
		if ch, err := profile.ChooseCRF(sw, profile.DefaultMetrics, ps.Slope, 10); err == nil {
			fmt.Printf("%s: CRF %d (per metric %v)\n", ps.Name, ch.CRF, ch.PerCRF)
			for _, why := range ch.Reasons {
				fmt.Println("   ", why)
			}
		} else {
			fmt.Printf("%s: %v\n", ps.Name, err)
		}
	}
	data, _ := json.MarshalIndent(sw, "", " ")
	return os.WriteFile(dir+"/sweep.json", data, 0o644)
}
