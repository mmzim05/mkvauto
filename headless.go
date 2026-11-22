//go:build headless

package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	"github.com/mmzim/mkvauto/internal/web"
)

// prepare writes a default config on first run (no prompts) and checks deps.
// First-run values come from MKVAUTO_RAW_DIR, MKVAUTO_ENCODED_DIR and
// MKVAUTO_DRIVE; everything else is edited later in the web UI.
func prepare(configPath string) error {
	if !setup.ConfigExists(configPath) {
		if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
			return err
		}
		err := setup.WriteDefaultConfig(configPath,
			envOr("MKVAUTO_RAW_DIR", "/media/raw"),
			envOr("MKVAUTO_ENCODED_DIR", "/media/encoded"),
			"",
			envOr("MKVAUTO_DRIVE", "/dev/sr0"),
			"")
		if err != nil {
			return err
		}
		fmt.Printf("Wrote default config to %s\n", configPath)
	}
	return setup.CheckDeps()
}

// run serves the web UI on MKVAUTO_LISTEN (default :8080) until SIGINT/SIGTERM.
func run(app *ui.WailsApp, assets fs.FS) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := web.NewServer(app, assets, "Start")
	app.Start(ctx, func(name string, data interface{}) {
		srv.Emit(name, data)
		logEvent(name, data)
	})

	addr := envOr("MKVAUTO_LISTEN", ":8080")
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

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
