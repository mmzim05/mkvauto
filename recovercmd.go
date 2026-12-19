package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/proc"
	"github.com/mmzim/mkvauto/internal/rescue"
)

// runRecover is `mkvauto recover PLAN`: it recovers the film of a damaged
// disc as the plan says, writes its progress for the app, and leaves its
// result in the plan's work folder. The app starts it in a session of its
// own (internal/app/recovery.go), so an update restart leaves it running.
func runRecover(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: mkvauto recover PLAN")
	}
	plan, err := rescue.LoadPlan(args[0])
	if err != nil {
		return err
	}
	// One program at a time reads a drive (internal/disk/lock.go).
	lock, err := disk.LockDrive(plan.Device)
	if err != nil {
		return fmt.Errorf("recover %s: %w", plan.Device, err)
	}
	defer lock.Unlock()
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx = proc.WithLimits(ctx, proc.Limits{Adaptive: plan.Adaptive})
	result, err := rescue.Run(ctx, plan, rescue.ExecRunner{},
		func(progress rescue.Progress) {
			if plan.Progress == "" {
				return
			}
			if err := rescue.SaveProgress(plan.Progress, progress); err != nil {
				fmt.Fprintf(os.Stderr, "Progress: %v\n", err)
			}
		})
	if err != nil {
		return err
	}
	return rescue.SaveResult(plan.Dir, result)
}
