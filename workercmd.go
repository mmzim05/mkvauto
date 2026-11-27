package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/mmzim/mkvauto/internal/worker"
)

// runWorker runs "mkvauto worker": take encode jobs from a main server.
// Flags fall back to MKVAUTO_WORKER_* environment variables, so the
// Docker image can be configured without a command line.
func runWorker(args []string) error {
	home, _ := os.UserHomeDir()
	hostname, _ := os.Hostname()
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	server := fs.String("server", os.Getenv("MKVAUTO_WORKER_SERVER"),
		"main mkvauto server, e.g. http://host:8081")
	join := fs.String("join", os.Getenv("MKVAUTO_WORKER_JOIN"),
		"one-time join code from the Workers dialog (first run only)")
	name := fs.String("name", envOr("MKVAUTO_WORKER_NAME", hostname), "name shown in the UI")
	dir := fs.String("dir", envOr("MKVAUTO_WORKER_DIR", filepath.Join(home, ".mkvauto", "worker")),
		"work directory (needs room for one raw rip and its encode)")
	threads := fs.Int("threads", envInt("MKVAUTO_WORKER_THREADS", max(runtime.NumCPU()-2, 1)),
		"CPU cores HandBrake may use (0 = all)")
	cpus := fs.String("cpus", os.Getenv("MKVAUTO_WORKER_CPUS"),
		"explicit core list for taskset, e.g. 10-19 (wins over --threads)")
	handbrake := fs.String("handbrake", envOr("MKVAUTO_HANDBRAKE", "HandBrakeCLI"), "HandBrakeCLI binary")
	fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	w, err := worker.New(ctx, worker.Options{
		Server: *server, JoinCode: *join, Name: *name, WorkDir: *dir,
		StatePath: filepath.Join(*dir, "worker.json"),
		Threads:   *threads, CPUs: *cpus, HandBrake: *handbrake,
	})
	if err != nil {
		return err
	}
	return w.Run(ctx)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	var n int
	if v := os.Getenv(key); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return fallback
}
