//go:build !headless

package main

import (
	"context"
	"io/fs"

	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	wails "github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// prepare runs the interactive first-run wizard, or offers to install missing deps.
// prepare never asks anything on the terminal (the app may have been
// started from a menu): a missing config gets defaults, and missing
// programs or drive access are reported inside the window.
func prepare(configPath string) error {
	_, err := setup.EnsureConfig(configPath, setup.Defaults{})
	return err
}

// run opens the desktop window.
func run(app *ui.WailsApp, assets fs.FS) error {
	return wails.Run(&options.App{
		Title:  "mkvauto",
		Width:  1280,
		Height: 900,
		AssetServer: &assetserver.Options{
			Assets:  assets,
			Handler: ui.ArtworkHandler(app),
		},
		BackgroundColour: &options.RGBA{R: 18, G: 18, B: 18, A: 255},
		OnStartup: func(ctx context.Context) {
			app.Start(ctx, func(name string, data interface{}) {
				wailsruntime.EventsEmit(ctx, name, data)
			})
		},
		Bind: []interface{}{app},
	})
}
