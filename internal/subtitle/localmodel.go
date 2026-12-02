package subtitle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/tools"
)

// The local vision model: GLM-OCR (MIT licence) run by llama.cpp's
// llama-server (Vulkan build: NVIDIA, AMD and Intel GPUs, else the CPU).
// Neither ships with mkvauto; the user downloads them from the settings.
// On Avatar's disputed lines it picked the right reading every time it
// was checked, at 0.08 s a line on an RTX 4080 Super and 0.7 s on the CPU.
const (
	llamaBuild     = "b12909"
	glmCommit      = "65a42de1148dbed2297e922b5dbc7d9b70c36578"
	glmPrompt      = "Text Recognition:"
	modelStartWait = 2 * time.Minute
)

// llamaServers are llama.cpp's Linux Vulkan builds per CPU architecture.
var llamaServers = map[string]tools.Remote{
	"amd64": {
		Name: "llama-" + llamaBuild + "-vulkan-x64.tar.gz",
		URL: "https://github.com/ggml-org/llama.cpp/releases/download/" +
			llamaBuild + "/llama-" + llamaBuild + "-bin-ubuntu-vulkan-x64.tar.gz",
		Size:   35927116,
		SHA256: "2de298831260fe95db04232a70094b12fd0cda334f90a7929804aaf04a0b55dc",
	},
	"arm64": {
		Name: "llama-" + llamaBuild + "-vulkan-arm64.tar.gz",
		URL: "https://github.com/ggml-org/llama.cpp/releases/download/" +
			llamaBuild + "/llama-" + llamaBuild + "-bin-ubuntu-vulkan-arm64.tar.gz",
		Size:   29134212,
		SHA256: "38a890119eedd1d6a0f21cd4f08c46be550e3c7249df548ca60c1a231337b868",
	},
}

// glmFiles are GLM-OCR's weights and its image encoder.
var glmFiles = []tools.Remote{
	{
		Name: "GLM-OCR-Q8_0.gguf",
		URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/" +
			glmCommit + "/GLM-OCR-Q8_0.gguf",
		Size:   950433408,
		SHA256: "45bc244a6446aff850521dc41f18bc8d7105ad5f0c2c8c28af04e7cc4f4d50b1",
	},
	{
		Name: "mmproj-GLM-OCR-Q8_0.gguf",
		URL: "https://huggingface.co/ggml-org/GLM-OCR-GGUF/resolve/" +
			glmCommit + "/mmproj-GLM-OCR-Q8_0.gguf",
		Size:   484403648,
		SHA256: "9c4b58e33e316ed142eb5dcb41abec3844d3e6e5dc361ffb782c3fa9d175141f",
	},
}

// LocalModelSize is the download size of the local vision model.
func LocalModelSize() int64 {
	size := llamaServers[runtime.GOARCH].Size
	for _, file := range glmFiles {
		size += file.Size
	}
	return size
}

// LocalModel is the downloadable vision model, kept in Dir. It runs only
// while a conversion needs it.
type LocalModel struct {
	Dir string

	mu     sync.Mutex
	users  int
	cmd    *exec.Cmd
	exited chan struct{}
	vision Vision
}

// serverPath is where llama-server is unpacked.
func (m *LocalModel) serverPath() string {
	return filepath.Join(m.Dir, "llama-"+llamaBuild, "llama-server")
}

// Installed reports whether the model and its server are downloaded.
func (m *LocalModel) Installed() bool {
	if _, err := os.Stat(m.serverPath()); err != nil {
		return false
	}
	for _, file := range glmFiles {
		info, err := os.Stat(filepath.Join(m.Dir, file.Name))
		if err != nil || info.Size() != file.Size {
			return false
		}
	}
	return true
}

// Download fetches the server and the model, reporting the bytes done of
// all of them.
func (m *LocalModel) Download(ctx context.Context,
	progress tools.Progress) error {
	server, ok := llamaServers[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("no llama.cpp build for %s", runtime.GOARCH)
	}
	total, before := LocalModelSize(), int64(0)
	report := func(done, _ int64) {
		if progress != nil {
			progress(before+done, total)
		}
	}
	if _, err := os.Stat(m.serverPath()); err != nil {
		archive, err := tools.Fetch(ctx, server, m.Dir, report)
		if err != nil {
			return err
		}
		err = tools.ExtractTarGz(archive,
			filepath.Join(m.Dir, "llama-"+llamaBuild))
		if err := errors.Join(err, os.Remove(archive)); err != nil {
			return fmt.Errorf("unpack llama.cpp: %w", err)
		}
	}
	before += server.Size
	for _, file := range glmFiles {
		if _, err := tools.Fetch(ctx, file, m.Dir, report); err != nil {
			return err
		}
		before += file.Size
	}
	return nil
}

// Remove deletes the downloaded server and model.
func (m *LocalModel) Remove() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.users > 0 {
		return errors.New("the vision model is reading subtitles")
	}
	return os.RemoveAll(m.Dir)
}

// Acquire starts the model (or joins a conversion already using it) and
// returns how to reach it. Every Acquire needs a Release.
func (m *LocalModel) Acquire(ctx context.Context) (Vision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil {
		select {
		case <-m.exited:
			m.cmd = nil
		default:
			m.users++
			return m.vision, nil
		}
	}
	if !m.Installed() {
		return Vision{}, errors.New("the vision model is not downloaded")
	}
	port, err := freePort()
	if err != nil {
		return Vision{}, err
	}
	cmd := exec.Command(m.serverPath(),
		"-m", filepath.Join(m.Dir, glmFiles[0].Name),
		"--mmproj", filepath.Join(m.Dir, glmFiles[1].Name),
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"-ngl", "99", "--no-webui")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return Vision{}, fmt.Errorf("start the vision model: %w", err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := waitHealthy(ctx, base, exited); err != nil {
		select {
		case <-exited:
			return Vision{}, fmt.Errorf("%w (%v)", err, waitErr)
		default:
			return Vision{}, errors.Join(err, cmd.Process.Kill())
		}
	}
	m.cmd, m.exited, m.users = cmd, exited, 1
	m.vision = Vision{URL: base + "/v1", Prompt: glmPrompt}
	return m.vision, nil
}

// Release ends one Acquire; the server stops when nobody uses it.
func (m *LocalModel) Release() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users--
	if m.users > 0 || m.cmd == nil {
		return nil
	}
	err := m.cmd.Process.Signal(syscall.SIGTERM)
	m.cmd = nil
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop the vision model: %w", err)
	}
	return nil
}

// waitHealthy waits until llama-server has loaded the model.
func waitHealthy(ctx context.Context, base string,
	exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(ctx, modelStartWait)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			base+"/health", nil)
		if err != nil {
			return err
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-exited:
			return errors.New("the vision model stopped while loading")
		case <-ctx.Done():
			return fmt.Errorf("the vision model did not start: %w", ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// freePort asks the system for a free TCP port on the loopback address.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a port for the vision model: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	return port, listener.Close()
}
