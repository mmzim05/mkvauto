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
	"github.com/mmzim/mkvauto/internal/setup"
	"github.com/mmzim/mkvauto/internal/ui"
	"github.com/mmzim/mkvauto/internal/update"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println("mkvauto " + update.Version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "worker" {
		if err := runWorker(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Worker: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "upload" {
		if err := runUpload(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Upload: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 2 && os.Args[1] == "clips" {
		if err := runClips(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Clips: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 2 && os.Args[1] == "analyze" {
		if err := runAnalyze(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Analyze: %v\n", err)
			os.Exit(1)
		}
		return
	}

	addFile := flag.String("add", "", "Add a file to the encoding queue (path to MKV file)")
	addDiscType := flag.String("type", "auto", "Disc type for added file: bluray, dvd, uhd, or auto (default: auto)")
	addOutput := flag.String("output", "", "Output path for encoded file (default: same directory with _encoded suffix)")
	flag.Parse()

	configPath := os.Getenv("MKVAUTO_CONFIG")
	if configPath == "" {
		homeDir, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Cannot determine home directory: %v\n", err)
			os.Exit(1)
		}
		configPath = filepath.Join(homeDir, ".config", "mkvauto", "config.yaml")
	}

	if err := prepare(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "Setup failed: %v\n", err)
		os.Exit(1)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	if err := setup.InstallRecommendedPresets(); err != nil {
		fmt.Fprintf(os.Stderr, "Could not install the recommended presets: %v\n", err)
	}

	if *addFile != "" {
		if err := addFileToQueue(cfg, *addFile, *addDiscType, *addOutput); err != nil {
			fmt.Fprintf(os.Stderr, "Error adding file to queue: %v\n", err)
			os.Exit(1)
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
		fmt.Fprintf(os.Stderr, "Failed to load frontend assets: %v\n", err)
		os.Exit(1)
	}

	app, err := ui.NewWailsApp(cfg, configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Setup failed: %v\n", err)
		os.Exit(1)
	}
	ui.SetWebDir(app, webDir)
	if err := run(app, assets, webListen(cfg)); err != nil {
		fmt.Fprintf(os.Stderr, "Application error: %v\n", err)
		os.Exit(1)
	}
}

func addFileToQueue(cfg *config.Config, sourcePath, discTypeStr, outputPath string) error {
	absSourcePath, err := filepath.Abs(sourcePath)
	if err != nil {
		return fmt.Errorf("invalid source path: %w", err)
	}

	if _, err := os.Stat(absSourcePath); os.IsNotExist(err) {
		return fmt.Errorf("source file does not exist: %s", absSourcePath)
	}

	var discType disk.DiscType
	switch strings.ToLower(discTypeStr) {
	case "bluray", "blu-ray", "br":
		discType = disk.DiscTypeBluRay
	case "dvd":
		discType = disk.DiscTypeDVD
	case "uhd", "uhd4k", "4k":
		discType = disk.DiscTypeUHD4K
	case "auto":
		info, err := os.Stat(absSourcePath)
		if err != nil {
			return fmt.Errorf("failed to stat file: %w", err)
		}
		if info.Size() > 8*1024*1024*1024 {
			discType = disk.DiscTypeBluRay
		} else {
			discType = disk.DiscTypeDVD
		}
	default:
		return fmt.Errorf("invalid disc type: %s (use bluray, dvd, uhd or auto)", discTypeStr)
	}

	var absOutputPath string
	if outputPath != "" {
		absOutputPath, err = filepath.Abs(outputPath)
		if err != nil {
			return fmt.Errorf("invalid output path: %w", err)
		}
	} else {
		dir := filepath.Dir(absSourcePath)
		base := filepath.Base(absSourcePath)
		ext := filepath.Ext(base)
		nameWithoutExt := strings.TrimSuffix(base, ext)
		if movie, ok := strings.CutSuffix(nameWithoutExt, " - Raw"); ok {
			// A library rip: its encode goes next to it as a second version.
			absOutputPath = filepath.Join(dir, movie+" - Encoded"+ext)
		} else {
			absOutputPath = filepath.Join(dir, nameWithoutExt+"_encoded"+ext)
		}
	}

	item := &encode.QueueItem{
		ID:         uuid.New().String(),
		SourcePath: absSourcePath,
		DestPath:   absOutputPath,
		DiscType:   discType,
		DiscName:   "Manual",
		TitleName:  filepath.Base(absSourcePath),
		Status:     encode.StatusQueued,
		Progress:   0,
		CreatedAt:  time.Now(),
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("queue location: %w", err)
	}
	queue := encode.NewQueue(filepath.Join(homeDir, ".mkvauto", "queue.json"))
	if err := queue.LoadState(); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("failed to load queue: %w", err)
		}
	}

	queue.Add(item)

	fmt.Printf("Added to queue:\n")
	fmt.Printf("  Source: %s\n", absSourcePath)
	fmt.Printf("  Output: %s\n", absOutputPath)
	fmt.Printf("  Type: %s\n", discType.String())

	return nil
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

// webListen is the address the web UI is served on: MKVAUTO_LISTEN, else
// web_listen from the config, else ":8080"; "" when set to "off".
func webListen(cfg *config.Config) string {
	addr := os.Getenv("MKVAUTO_LISTEN")
	if addr == "" {
		addr = cfg.WebListen
	}
	switch addr {
	case "":
		return ":8080"
	case "off":
		return ""
	}
	return addr
}
