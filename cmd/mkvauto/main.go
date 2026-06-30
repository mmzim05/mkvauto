package main

import (
	"embed"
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
	wails "github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
)

//go:embed all:frontend
var frontendFS embed.FS

func main() {
	addFile := flag.String("add", "", "Add a file to the encoding queue (path to MKV file)")
	addDiscType := flag.String("type", "auto", "Disc type for added file: bluray, dvd, or auto (default: auto)")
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

	if !setup.ConfigExists(configPath) {
		if err := setup.RunWizard(configPath); err != nil {
			fmt.Fprintf(os.Stderr, "Setup failed: %v\n", err)
			os.Exit(1)
		}
	} else {
		if err := setup.CheckAndInstallDeps(); err != nil {
			fmt.Fprintf(os.Stderr, "Dependency check failed: %v\n", err)
			os.Exit(1)
		}
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	if *addFile != "" {
		if err := addFileToQueue(cfg, *addFile, *addDiscType, *addOutput); err != nil {
			fmt.Fprintf(os.Stderr, "Error adding file to queue: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Successfully added %s to encoding queue\n", *addFile)
		return
	}

	assets, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load frontend assets: %v\n", err)
		os.Exit(1)
	}

	wailsApp := ui.NewWailsApp(cfg, configPath)

	if err := wails.Run(&options.App{
		Title:  "mkvauto",
		Width:  1280,
		Height: 900,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 18, G: 18, B: 18, A: 255},
		OnStartup:        wailsApp.Startup,
		OnShutdown:       wailsApp.Shutdown,
		Bind:             []interface{}{wailsApp},
	}); err != nil {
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
		return fmt.Errorf("invalid disc type: %s (use bluray, dvd, or auto)", discTypeStr)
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
		absOutputPath = filepath.Join(dir, nameWithoutExt+"_encoded"+ext)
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

	homeDir, _ := os.UserHomeDir()
	stateDir := filepath.Join(homeDir, ".mkvauto")
	statePath := filepath.Join(stateDir, "queue.json")

	queue := encode.NewQueue(statePath)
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
