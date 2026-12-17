package app

import (
	"context"

	"github.com/mmzim/mkvauto/internal/makemkv"
)

// ripper is what the app needs of MakeMKV: scanning a disc, ripping one of
// its titles, and pausing the rips. *makemkv.Client is the real one.
type ripper interface {
	ScanDisc(ctx context.Context, device string, statusCh chan<- string,
		progressCh chan<- float64) (*makemkv.ScanResult, error)
	RipTitle(ctx context.Context, device string, titleID int, outputDir string,
		progressCh chan<- float64, logCh chan<- string) error
	PauseRip(device string) error
	ResumeRip(device string) error
	RippingDevices() []string
}
