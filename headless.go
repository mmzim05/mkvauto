//go:build headless

package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"syscall"

	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	"github.com/mmzim/mkvauto/internal/web"
)

// prepare writes a default config on first run (no prompts) and checks deps.
// First-run values come from MKVAUTO_RAW_DIR, MKVAUTO_ENCODED_DIR and
// MKVAUTO_DRIVE; everything else is edited later in the web UI.
func prepare(configPath string) error {
	created, err := setup.EnsureConfig(configPath, setup.Defaults{
		RawDir:     os.Getenv("MKVAUTO_RAW_DIR"),
		EncodedDir: envOr("MKVAUTO_ENCODED_DIR", "/media"),
	})
	if created {
		fmt.Printf("Wrote default config to %s\n", configPath)
	}
	return err
}

// run serves the web UI on addr until SIGINT/SIGTERM. Headless has no
// window, so "off" still serves on the default address.
func run(app *ui.WailsApp, assets fs.FS, addr string) error {
	if addr == "" {
		addr = defaultWebListen
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ui.SetQuit(app, stop)

	srv := web.NewServer(app, assets, "Start")
	srv.Handle("GET /artwork/", ui.ArtworkHandler(app))
	app.Start(ctx, func(name string, data interface{}) {
		srv.Emit(name, data)
		logEvent(name, data)
	})

	fmt.Printf("mkvauto web UI listening on %s\n", addr)
	return srv.ListenAndServe(ctx, addr)
}

// logEvent mirrors log lines and errors to stdout for `docker logs`.
func logEvent(name string, data interface{}) {
	m, _ := data.(map[string]interface{})
	switch name {
	case "log":
		fmt.Println(m["line"])
	case "error", "fatal-error":
		if id, ok := m["driveID"]; ok && id != "" {
			fmt.Printf("%s [%v]: %v\n", name, id, m["error"])
		} else {
			fmt.Printf("%s: %v\n", name, m["error"])
		}
	case "license:needed":
		fmt.Println("MakeMKV license needed: enter it in the web UI")
	}
}
