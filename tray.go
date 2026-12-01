//go:build !headless

package main

import (
	"context"
	"strings"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// trayAvailable reports whether the desktop shows tray icons (a
// StatusNotifierWatcher on the session bus). Without one the window must
// not hide on close, or the app could not be reached again.
func trayAvailable() bool {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	var owned bool
	err = conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0,
		"org.kde.StatusNotifierWatcher").Store(&owned)
	return err == nil && owned
}

// startTray shows the tray icon: a click opens the window; the menu also
// opens the web UI (when served) and quits.
func startTray(ctx context.Context, webURL string) {
	start, _ := systray.RunWithExternalLoop(func() {
		systray.SetIcon(appIcon)
		systray.SetTitle("mkvauto")
		systray.SetTooltip("mkvauto: rips and encodes keep running while the window is closed")
		systray.SetOnTapped(func() { showWindow(ctx) })

		open := systray.AddMenuItem("Open mkvauto", "Show the window")
		var web *systray.MenuItem
		if webURL != "" {
			web = systray.AddMenuItem("Open web UI", webURL)
		} else {
			web = &systray.MenuItem{ClickedCh: make(chan struct{})}
		}
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop mkvauto, including running rips and encodes")
		go func() {
			for {
				select {
				case <-open.ClickedCh:
					showWindow(ctx)
				case <-web.ClickedCh:
					wailsruntime.BrowserOpenURL(ctx, webURL)
				case <-quit.ClickedCh:
					wailsruntime.Quit(ctx)
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}, nil)
	start()
}

// showWindow brings the window back after it was closed to the tray.
func showWindow(ctx context.Context) {
	wailsruntime.WindowShow(ctx)
	wailsruntime.WindowUnminimise(ctx)
}

// webURL is the local address of the web UI for addr (":8080" becomes
// http://localhost:8080), or "" when it is not served.
func webURL(addr string) string {
	if addr == "" {
		return ""
	}
	if strings.HasPrefix(addr, ":") {
		addr = "localhost" + addr
	}
	return "http://" + addr
}
