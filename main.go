package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mmzim/mkvauto/internal/config"
	"github.com/mmzim/mkvauto/internal/disk"
	"github.com/mmzim/mkvauto/internal/encode"
	"github.com/mmzim/mkvauto/internal/profile"
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	"github.com/mmzim/mkvauto/internal/update"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("mkvauto " + update.Version)
		return
	}
	if runSubcommand(os.Args[1:]) {
		return
	}

	addFile := flag.String("add", "", "Add a file to the encoding queue (path to MKV file)")
	addDiscType := flag.String("type", "auto", "Disc type for added file: bluray, dvd, uhd, or auto (default: auto)")
	addOutput := flag.String("output", "", "Output path for encoded file (default: same directory with _encoded suffix)")
	flag.Parse()

	configPath, err := configFile()
	if err != nil {
		exitWith("Cannot determine home directory: %v", err)
	}
	if err := prepare(configPath); err != nil {
		exitWith("Setup failed: %v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		exitWith("Error loading config: %v", err)
	}
	profile.SetClipsDir(cfg.ClipsDir)
	if err := setup.InstallRecommendedPresets(); err != nil {
		fmt.Fprintf(os.Stderr, "Could not install the recommended presets: %v\n", err)
	}

	if *addFile != "" {
		if err := addFileToQueue(*addFile, *addDiscType, *addOutput); err != nil {
			exitWith("Error adding file to queue: %v", err)
		}
		fmt.Printf("Successfully added %s to encoding queue\n", *addFile)
		return
	}

	// An update leaves its page beside the old one; it takes over now,
	// before anything is served.
	if err := update.ApplyStaged(webDirs()); err != nil {
		fmt.Fprintf(os.Stderr, "Could not apply the updated page: %v\n", err)
	}
	assets, webDir, err := frontendAssets()
	if err != nil {
		exitWith("Failed to load frontend assets: %v", err)
	}
	app, err := ui.NewAPI(cfg, configPath)
	if err != nil {
		exitWith("Setup failed: %v", err)
	}
	ui.SetWebDir(app, webDir)
	if err := run(app, assets, webListen(cfg)); err != nil {
		exitWith("Application error: %v", err)
	}
}

// exitWith prints the message to stderr and ends the program with code 1.
func exitWith(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

// configFile is the config's path: $MKVAUTO_CONFIG, else the user's.
func configFile() (string, error) {
	if path := os.Getenv("MKVAUTO_CONFIG"); path != "" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "mkvauto", "config.yaml"), nil
}

// addFileToQueue queues sourcePath for encoding as a disc of discTypeStr
// (or by its size); the encode goes to outputPath, else next to the file.
func addFileToQueue(sourcePath, discTypeStr, outputPath string) error {
	source, err := filepath.Abs(sourcePath)
	if err != nil {
		return fmt.Errorf("invalid source path: %w", err)
	}
	info, err := os.Stat(source)
	if err != nil {
		return fmt.Errorf("source file: %w", err)
	}
	discType, err := parseDiscType(discTypeStr, info.Size())
	if err != nil {
		return err
	}
	output := defaultOutput(source)
	if outputPath != "" {
		if output, err = filepath.Abs(outputPath); err != nil {
			return fmt.Errorf("invalid output path: %w", err)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("queue location: %w", err)
	}
	queue := encode.NewQueue(filepath.Join(home, ".mkvauto", "queue.json"))
	if err := queue.LoadState(); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to load queue: %w", err)
	}
	err = queue.Add(&encode.QueueItem{
		ID:         uuid.New().String(),
		SourcePath: source,
		DestPath:   output,
		DiscType:   discType,
		DiscName:   "Manual",
		TitleName:  filepath.Base(source),
		Status:     encode.StatusQueued,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		return fmt.Errorf("add to the queue: %w", err)
	}
	fmt.Printf("Added to queue:\n  Source: %s\n  Output: %s\n  Type: %s\n",
		source, output, discType.String())
	return nil
}

// parseDiscType reads the --type flag; "auto" calls a file over 8 GiB a
// Blu-ray and a smaller one a DVD.
func parseDiscType(text string, size int64) (disk.DiscType, error) {
	switch strings.ToLower(text) {
	case "bluray", "blu-ray", "br":
		return disk.DiscTypeBluRay, nil
	case "dvd":
		return disk.DiscTypeDVD, nil
	case "uhd", "uhd4k", "4k":
		return disk.DiscTypeUHD4K, nil
	case "auto":
		if size > 8<<30 {
			return disk.DiscTypeBluRay, nil
		}
		return disk.DiscTypeDVD, nil
	}
	return 0, fmt.Errorf("invalid disc type: %s (use bluray, dvd, uhd or auto)", text)
}

// defaultOutput is where the encode of source goes: a library rip's encode
// next to it as its second version, else beside the file with _encoded.
func defaultOutput(source string) string {
	dir, base := filepath.Split(source)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)
	if movie, ok := strings.CutSuffix(name, " - Raw"); ok {
		return filepath.Join(dir, movie+" - Encoded"+ext)
	}
	return filepath.Join(dir, name+"_encoded"+ext)
}

// webDirs are the folders the page (index.html, app.js, style.css) is read
// from, in order: "frontend" next to the program (a build in the repo), a
// per-user install, then the system install.
func webDirs() []string {
	dirs := []string{}
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			dirs = append(dirs, filepath.Join(filepath.Dir(exe), "frontend"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "share", "mkvauto", "web"))
	}
	return append(dirs, "/usr/share/mkvauto/web")
}

// frontendAssets returns the page for the desktop window and the web
// server. It is read from disk on every request, so page changes go live
// on a reload; only Go changes need a rebuild.
func frontendAssets() (fs.FS, string, error) {
	dirs := webDirs()
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
			fmt.Printf("Serving the page from %s\n", dir)
			return os.DirFS(dir), dir, nil
		}
	}
	return nil, "", fmt.Errorf("no index.html in %s", strings.Join(dirs, " or "))
}

// defaultWebListen keeps the page on this computer.
const defaultWebListen = "127.0.0.1:8080"

// webListen is the address the web UI is served on: MKVAUTO_LISTEN, else
// web_listen from the config, else this computer only; "" when set to
// "off". The page has no login, so it is not offered to the network unless
// asked (a Tailscale node reaches it with `tailscale serve`).
func webListen(cfg *config.Config) string {
	addr := os.Getenv("MKVAUTO_LISTEN")
	if addr == "" {
		addr = cfg.WebListen
	}
	switch addr {
	case "":
		return defaultWebListen
	case "off":
		return ""
	}
	return addr
}
