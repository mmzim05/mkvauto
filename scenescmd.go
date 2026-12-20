package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/mmzim/mkvauto/internal/profile"
)

// runScenes runs "mkvauto scenes FILE DIR [nofiles]": phase 1 of the
// encoder tuning (#124). It cuts the film into scenes, groups the ones
// that look alike and writes scenes.json, groups.json and one 4 s FFV1
// clip per scene into DIR/clips ("nofiles" leaves the clips out).
func runScenes(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: mkvauto scenes FILE DIR [nofiles]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	pass, err := profile.PassScenes(ctx, args[0], args[1],
		profile.ScenePassOptions{NoClips: len(args) > 2 && args[2] == "nofiles"})
	if pass != nil {
		long := 0.0
		for _, s := range pass.Scenes {
			long += s.End - s.Start
		}
		fmt.Printf("%d scenes in %d groups over %.0f s (%.0f s wall)\n",
			len(pass.Scenes), len(pass.Groups), long, time.Since(start).Seconds())
	}
	return err
}
