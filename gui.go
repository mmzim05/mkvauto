//go:build !headless

package main

import (
	"context"
	_ "embed"
	"fmt"
	"io/fs"
	"os"

	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	"github.com/mmzim/mkvauto/internal/web"
	wails "github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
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

//go:embed build/appicon.png
var appIcon []byte

func init() {
	// WebKitGTK's DMABUF renderer can kill the window on Wayland with
	// NVIDIA explicit sync ("Missing acquire timeline", Gdk error 71).
	// The page is light, so the plain renderer costs nothing. An explicit
	// value from the user wins.
	if _, set := os.LookupEnv("WEBKIT_DISABLE_DMABUF_RENDERER"); !set {
		os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
	}
}

// run opens the desktop window and serves the same app as the web UI on
// addr ("" for the window only): a browser on any machine then sees the
// same drives, queue and encode workers as the window.
//
// With a system tray, closing the window only hides it: rips and encodes
// go on, and the tray icon opens the window again or quits. Starting
// mkvauto again shows the running window instead of a second app.
// maxWindowSize is larger than any monitor, so the size hint of the window
// never limits it.
const maxWindowSize = 16384

func run(app *ui.API, assets fs.FS, addr string) error {
	srv := web.NewServer(app, assets, "Start")
	srv.Handle("GET /artwork/", ui.ArtworkHandler(app))
	hasTray := trayAvailable()
	var appCtx context.Context
	return wails.Run(&options.App{
		Title:     "mkvauto",
		Width:     1280,
		Height:    900,
		MinWidth:  800,
		MinHeight: 600,
		// Wails caps the window at the monitor's size as GDK reports it
		// (1920x1080 on a 2560x1440 monitor at scale 1.25), which kept the
		// window from tiling or going fullscreen at the real size. Any
		// larger cap lifts that.
		MaxWidth:          maxWindowSize,
		MaxHeight:         maxWindowSize,
		HideWindowOnClose: hasTray,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "io.github.mmzim.mkvauto",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if appCtx != nil {
					showWindow(appCtx)
				}
			},
		},
		Linux: &linux.Options{Icon: appIcon, ProgramName: "mkvauto"},
		AssetServer: &assetserver.Options{
			Assets:  assets,
			Handler: ui.ArtworkHandler(app),
		},
		BackgroundColour: &options.RGBA{R: 18, G: 18, B: 18, A: 255},
		OnStartup: func(ctx context.Context) {
			appCtx = ctx
			ui.SetQuit(app, func() { wailsruntime.Quit(ctx) })
			if hasTray {
				startTray(ctx, webURL(addr))
			}
			emit := func(name string, data interface{}) {
				wailsruntime.EventsEmit(ctx, name, data)
				srv.Emit(name, data)
			}
			app.Start(ctx, emit)
			if addr == "" {
				return
			}
			go func() {
				if err := srv.ListenAndServe(ctx, addr); err != nil {
					emit("error", map[string]interface{}{
						"error": fmt.Sprintf("Web UI could not start on %s: %v", addr, err)})
				}
			}()
		},
		Bind: []interface{}{app},
	})
}
