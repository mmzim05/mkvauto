// Package sysstats reads how busy this machine is: CPU, memory, GPUs and
// temperatures. The app shows it for its own worker card, and each
// remote worker sends it with its claims and heartbeats.
package sysstats

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stats is how busy a machine is.
type Stats struct {
	CPU      float64 `json:"cpu"` // percent of all cores
	Cores    int     `json:"cores"`
	MemUsed  uint64  `json:"mem_used"` // bytes
	MemTotal uint64  `json:"mem_total"`
	GPUs     []GPU   `json:"gpus"`
	Temps    []Temp  `json:"temps"`
}

// Temp is one temperature sensor: the CPU, memory or a drive.
type Temp struct {
	Name string `json:"name"`
	// Title says which device it is (a drive's model).
	Title string  `json:"title,omitempty"`
	C     float64 `json:"c"` // degrees Celsius
	// Hot is the sensor's critical temperature, else hotTemp.
	Hot float64 `json:"hot"`
	// ID names a drive's sensor by its controller (nvme0), so the page can
	// show it on that drive's storage bar.
	ID string `json:"id,omitempty"`
	// Device is the controller's sysfs folder.
	Device string `json:"-"`
}

// hotTemp is when a sensor without a critical temperature shows red.
const hotTemp = 85.0

// hotCPU is that for a CPU, whose rated maximum is near 95 °C (Ryzen
// Tctl) and which reaches the 80s while encoding.
const hotCPU = 95.0

// GPU is one graphics card.
type GPU struct {
	Name     string  `json:"name"`
	Busy     float64 `json:"busy"`     // percent
	Temp     float64 `json:"temp"`     // degrees Celsius, 0 if unknown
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

// Read reads CPU, memory and GPU use. CPU use is measured since the
// previous call, so the first call reports 0.
func Read() Stats {
	stats := Stats{Cores: runtime.NumCPU(), GPUs: gpuStats()}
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
	stats.Temps = ReadTemps()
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
func gpuStats() []GPU {
	if gpus := nvidiaStats(); len(gpus) > 0 {
		return gpus
	}
	return amdStats()
}

func nvidiaStats() []GPU {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gpuTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=name,utilization.gpu,memory.used,memory.total,temperature.gpu",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	var gpus []GPU
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, ",")
		if len(parts) != 5 {
			continue
		}
		number := func(i int) float64 {
			n, _ := strconv.ParseFloat(strings.TrimSpace(parts[i]), 64)
			return n
		}
		gpus = append(gpus, GPU{
			Name:     strings.TrimSpace(parts[0]),
			Busy:     number(1),
			MemUsed:  uint64(number(2)) << 20, // MiB
			MemTotal: uint64(number(3)) << 20,
			Temp:     number(4),
		})
	}
	return gpus
}

func amdStats() []GPU {
	cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device/gpu_busy_percent")
	var gpus []GPU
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
		gpus = append(gpus, GPU{
			Name:     "AMD " + filepath.Base(filepath.Dir(device)),
			Busy:     float64(read("gpu_busy_percent")),
			MemUsed:  read("mem_info_vram_used"),
			MemTotal: read("mem_info_vram_total"),
			Temp:     amdTemp(device),
		})
	}
	return gpus
}

// amdTemp reads an AMD card's edge temperature from its hwmon folder.
func amdTemp(device string) float64 {
	inputs, _ := filepath.Glob(filepath.Join(device, "hwmon", "hwmon*", "temp1_input"))
	for _, input := range inputs {
		if c, ok := readMilli(input); ok {
			return c
		}
	}
	return 0
}

// ReadTemps reads the CPU, memory and NVMe drive sensors from hwmon: the
// CPU package (k10temp Tctl, zenpower Tdie, coretemp package), each DDR5
// module (spd5118) and each NVMe drive (Composite, its model as title).
// Graphics cards come with their GPU.
func ReadTemps() []Temp {
	monitors, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	sort.Slice(monitors, func(i, j int) bool {
		return hwmonNumber(monitors[i]) < hwmonNumber(monitors[j])
	})
	var cpu, memory, drives []Temp
	for _, dir := range monitors {
		data, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil {
			continue
		}
		switch strings.TrimSpace(string(data)) {
		case "k10temp", "zenpower", "coretemp":
			if t, ok := sensor(dir, "CPU", "Tctl", "Tdie", "Package id 0"); ok {
				if t.Hot == hotTemp {
					t.Hot = hotCPU // CPUs run this hot under an encode
				}
				cpu = append(cpu, t)
			}
		case "spd5118":
			if t, ok := sensor(dir, "RAM", ""); ok {
				memory = append(memory, t)
			}
		case "nvme":
			name := fmt.Sprintf("SSD %d", len(drives)+1)
			if t, ok := sensor(dir, name, "Composite"); ok {
				if model, err := os.ReadFile(filepath.Join(dir, "device", "model")); err == nil {
					t.Title = strings.TrimSpace(string(model))
				}
				if device, err := filepath.EvalSymlinks(filepath.Join(dir, "device")); err == nil {
					t.Device, t.ID = device, filepath.Base(device)
				}
				drives = append(drives, t)
			}
		}
	}
	// Several memory modules show as the warmest one.
	if len(memory) > 1 {
		warmest := memory[0]
		for _, t := range memory[1:] {
			if t.C > warmest.C {
				warmest = t
			}
		}
		memory = []Temp{warmest}
	}
	return append(append(cpu, memory...), drives...)
}

// sensor reads the first of the labelled inputs in a hwmon folder that
// exists; the label "" stands for temp1 when it has no label.
func sensor(dir, name string, labels ...string) (Temp, bool) {
	inputs, _ := filepath.Glob(filepath.Join(dir, "temp*_input"))
	sort.Strings(inputs)
	for _, want := range labels {
		for _, input := range inputs {
			base := strings.TrimSuffix(input, "_input")
			label, err := os.ReadFile(base + "_label")
			if (err == nil && strings.TrimSpace(string(label)) != want) ||
				(err != nil && (want != "" || filepath.Base(base) != "temp1")) {
				continue
			}
			c, ok := readMilli(input)
			if !ok {
				continue
			}
			hot, ok := readMilli(base + "_crit")
			if !ok || hot <= 0 || hot > 150 {
				hot = hotTemp
			}
			return Temp{Name: name, C: c, Hot: hot}, true
		}
	}
	return Temp{}, false
}

// readMilli reads a sysfs value in thousandths.
func readMilli(path string) (float64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	if err != nil {
		return 0, false
	}
	return n / 1000, true
}

// hwmonNumber orders hwmon folders numerically (hwmon10 after hwmon9).
func hwmonNumber(dir string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(filepath.Base(dir), "hwmon"))
	return n
}
