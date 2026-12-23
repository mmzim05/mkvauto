package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// grainTableFile is the pattern of the table file applyGrainTable hands
// grav1synth.
const grainTableFile = ".grain-*.tbl"

// applyGrainTable writes table into the AV1 file in as out.
func applyGrainTable(ctx context.Context, grav1synth, in, out,
	table string) (err error) {
	tableFile, err := os.CreateTemp(filepath.Dir(out), grainTableFile)
	if err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	defer func() { err = errors.Join(err, removeIfExists(tableFile.Name())) }()
	if _, err := tableFile.WriteString(table); err != nil {
		return errors.Join(fmt.Errorf("grain table: %w", err), tableFile.Close())
	}
	if err := tableFile.Close(); err != nil {
		return fmt.Errorf("grain table: %w", err)
	}
	// Generous: grav1synth rewrites the whole file, which is big.
	if _, err := run(ctx, 2*time.Hour, grav1synth, "apply", in, "-o", out,
		"-g", tableFile.Name(), "--replace", "-y"); err != nil {
		return fmt.Errorf("grav1synth apply: %w", err)
	}
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// hoursMinutes writes d as "2 h 05 min".
func hoursMinutes(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%d h %02d min", minutes/60, minutes%60)
}
