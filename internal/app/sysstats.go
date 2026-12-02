package app

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SystemStats is how busy this machine is, for the stats card.
type SystemStats struct {
	CPU      float64   `json:"cpu"` // percent of all cores
	Cores    int       `json:"cores"`
	MemUsed  uint64    `json:"mem_used"` // bytes
	MemTotal uint64    `json:"mem_total"`
	GPUs     []GPUStat `json:"gpus"`
}

// GPUStat is one graphics card.
type GPUStat struct {
	Name     string  `json:"name"`
	Busy     float64 `json:"busy"`     // percent
	MemUsed  uint64  `json:"mem_used"` // bytes
	MemTotal uint64  `json:"mem_total"`
}

// cpuSample is the busy and total jiffies of /proc/stat's cpu line.
type cpuSample struct {
	busy, total uint64
}

// cpuMeter remembers the previous sample: CPU use is the change since then.
var cpuMeter struct {
	mu   sync.Mutex
	last cpuSample
}

// gpuTimeout bounds nvidia-smi, which can hang while a driver resets.
const gpuTimeout = 2 * time.Second

// GetSystemStats reads CPU, memory and GPU use. CPU use is measured since
// the previous call, so the first call reports 0.
func (a *App) GetSystemStats() SystemStats {
	stats := SystemStats{Cores: runtime.NumCPU(), GPUs: gpuStats()}
	if sample, ok := readCPU(); ok {
		cpuMeter.mu.Lock()
		last := cpuMeter.last
		cpuMeter.last = sample
		cpuMeter.mu.Unlock()
		if total := sample.total - last.total; last.total > 0 && total > 0 {
			stats.CPU = 100 * float64(sample.busy-last.busy) / float64(total)
		}
	}
	stats.MemTotal, stats.MemUsed = readMemory()
	return stats
}

// readCPU reads the cpu line of /proc/stat: user nice system idle iowait
// irq softirq steal; idle and iowait are not busy.
func readCPU() (cpuSample, bool) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return cpuSample{}, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return cpuSample{}, false
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 9 || fields[0] != "cpu" {
		return cpuSample{}, false
	}
	var sample cpuSample
	for i, field := range fields[1:9] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			return cpuSample{}, false
		}
		sample.total += n
		if i != 3 && i != 4 {
			sample.busy += n
		}
	}
	return sample, true
}

// readMemory returns total and used memory (total minus available).
func readMemory() (total, used uint64) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer file.Close()
	var available uint64
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = kb * 1024
		case "MemAvailable:":
			available = kb * 1024
		}
	}
	if available > total {
		return total, 0
	}
	return total, total - available
}

// gpuStats reads NVIDIA cards through nvidia-smi, else AMD cards from
// sysfs. A machine with neither has none.
func gpuStats() []GPUStat {
	if gpus := nvidiaStats(); len(gpus) > 0 {
		return gpus
	}
	return amdStats()
}

func nvidiaStats() []GPUStat {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gpuTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=name,utilization.gpu,memory.used,memory.total",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	var gpus []GPUStat
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, ",")
		if len(parts) != 4 {
			continue
		}
		number := func(i int) float64 {
			n, _ := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
			return n
		}
		gpus = append(gpus, GPUStat{
			Name:     strings.TrimSpace(parts[0]),
			Busy:     number(1),
			MemUsed:  uint64(number(2)) << 20, // MiB
			MemTotal: uint64(number(3)) << 20,
		})
	}
	return gpus
}

func amdStats() []GPUStat {
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device/gpu_busy_percent")
	var gpus []GPUStat
	for _, busyFile := range cards {
		device := filepath.Dir(busyFile)
		read := func(name string) uint64 {
			data, err := os.ReadFile(filepath.Join(device, name))
			if err != nil {
				return 0
			}
			n, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
			return n
		}
		gpus = append(gpus, GPUStat{
			Name:     "AMD " + filepath.Base(filepath.Dir(device)),
			Busy:     float64(read("gpu_busy_percent")),
			MemUsed:  read("mem_info_vram_used"),
			MemTotal: read("mem_info_vram_total"),
		})
	}
	return gpus
}
