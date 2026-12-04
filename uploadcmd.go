package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/mmzim/mkvauto/internal/library"
)

// runUpload is `mkvauto upload PLAN`: it copies what the plan lists to the
// target drive and records its progress for the app, which starts it in a
// session of its own (internal/app/upload.go).
func runUpload(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: mkvauto upload PLAN")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var plan library.UploadPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return fmt.Errorf("read %s: %w", args[0], err)
	}
	var last time.Time
	var lastStep string
	return library.RunUpload(plan, func(step string, done, total int64) {
		if plan.Progress == "" || (step == lastStep && time.Since(last) < time.Second) {
			return
		}
		last, lastStep = time.Now(), step
		library.WriteUploadProgress(plan.Progress,
			library.UploadProgress{Step: step, Done: done, Total: total})
	})
}
