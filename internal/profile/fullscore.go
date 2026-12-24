package profile

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed cvvdp_score.py
var cvvdpScript []byte

// CVVDP scores a clip with ColorVideoVDP through a Python with torch and
// pycvvdp (CVVDPPython: MKVAUTO_CVVDP_PYTHON, else the tuning Python). On
// a CPU a frame takes about 0.7 s, so MaxFrames limits it (default 24 on a
// CPU-only machine is the caller's choice; 0 scores every frame).
type CVVDP struct {
	Python    string
	MaxFrames int
	Dir       string // where the script is unpacked ("" : a temporary folder)
	// CPU: there is no GPU, so scores may run side by side (see Score).
	CPU bool
}

var cvvdpMu sync.Mutex

// CVVDPPython is the interpreter for ColorVideoVDP.
func CVVDPPython() string {
	if p := os.Getenv("MKVAUTO_CVVDP_PYTHON"); p != "" {
		return p
	}
	return PythonCommand()
}

func (c CVVDP) python() string {
	if c.Python == "" {
		return CVVDPPython()
	}
	return c.Python
}

// Check says why ColorVideoVDP cannot run, or nil.
func (c CVVDP) Check(ctx context.Context) error {
	lacks, err := PythonLacks(ctx, c.python(), "torch", "pycvvdp", "cv2")
	if err != nil {
		return err
	}
	if len(lacks) > 0 {
		return fmt.Errorf("%s lacks %s (MKVAUTO_CVVDP_PYTHON; pip install torch cvvdp opencv-python-headless)",
			c.python(), strings.Join(lacks, ", "))
	}
	return nil
}

// hasGPU says whether the interpreter's torch finds a GPU.
func (c CVVDP) hasGPU(ctx context.Context) bool {
	out, err := run(ctx, time.Minute, c.python(), "-c", "import torch; print(torch.cuda.is_available())")
	return err != nil || strings.TrimSpace(string(out)) != "False" // unsure: one at a time
}

// Score is ColorVideoVDP's JOD of dist against ref.
func (c CVVDP) Score(ctx context.Context, ref, dist string) (map[string]float64, error) {
	dir := c.Dir
	if dir == "" {
		d, err := os.MkdirTemp("", "mkvauto-cvvdp-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(d)
		dir = d
	}
	script := filepath.Join(dir, "cvvdp_score.py")
	if err := os.WriteFile(script, cvvdpScript, 0o644); err != nil {
		return nil, err
	}
	// One at a time on a GPU: two runs side by side (the tuner scores groups in
	// parallel) can run it out of memory. On a CPU, four runs of 2 threads give
	// a third more scores an hour than one of 8 (OMP_NUM_THREADS sets them).
	if !c.CPU {
		cvvdpMu.Lock()
		defer cvvdpMu.Unlock()
	}
	out, err := run(ctx, 2*60*60*1e9, c.python(), script, ref, dist, strconv.Itoa(c.MaxFrames))
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 600 {
			msg = "..." + msg[len(msg)-600:] // the end of a traceback is the error
		}
		return nil, fmt.Errorf("cvvdp: %w: %s", err, msg)
	}
	lines := strings.Fields(string(out))
	if len(lines) == 0 {
		return nil, fmt.Errorf("cvvdp printed nothing")
	}
	jod, err := strconv.ParseFloat(lines[len(lines)-1], 64)
	if err != nil {
		return nil, fmt.Errorf("cvvdp printed %q", out)
	}
	return map[string]float64{"cvvdp": jod}, nil
}

// FullScore scores a distorted clip on every metric of DefaultMetrics:
// VMAF (mean, 1% low) and CAMBI, XPSNR, detail loss and softness, and
// ColorVideoVDP when cv is not nil. A metric that fails to run is left out
// of the result and its error goes to onError (nil: ignored), so one
// missing tool leaves a gap the plan reports, not a failed run.
func FullScore(cv *CVVDP, onError func(metric string, err error)) ScoreFunc {
	fail := func(m string, err error) {
		if onError != nil {
			onError(m, err)
		}
	}
	var refEdges sync.Map // a sweep scores every CRF against the same clip: measure it once
	edgesOfRef := func(ctx context.Context, ref string) (float64, error) {
		st, err := os.Stat(ref)
		if err != nil {
			return 0, err
		}
		key := fmt.Sprint(ref, st.Size(), st.ModTime().UnixNano())
		if v, ok := refEdges.Load(key); ok {
			return v.(float64), nil
		}
		v, err := edgeEnergy(ctx, ref)
		if err == nil {
			refEdges.Store(key, v)
		}
		return v, err
	}
	return func(ctx context.Context, ref, dist string) (map[string]float64, error) {
		t := time.Now()
		lap := func(name string, scores map[string]float64) { // "t_<metric>": seconds it took, for the time budget
			scores["t_"+name] = time.Since(t).Seconds()
			t = time.Now()
		}
		scores, err := VMAFScore(ctx, ref, dist)
		if err != nil {
			return nil, err // VMAF is the base: without it the point is no use
		}
		lap("vmaf", scores)
		if x, err := xpsnrOf(ctx, ref, dist, 0, 0); err == nil {
			scores["xpsnr"] = x
		} else {
			fail("xpsnr", err)
		}
		lap("xpsnr", scores)
		if d, err := DetailLoss(ctx, ref, dist); err == nil {
			scores["detail_loss"] = d
		} else {
			fail("detail_loss", err)
		}
		lap("detail_loss", scores)
		src, e1 := edgesOfRef(ctx, ref)
		enc, e2 := edgeEnergy(ctx, dist)
		if e1 == nil && e2 == nil {
			scores["softness"] = softness(src, enc)
		} else {
			fail("softness", fmt.Errorf("%v %v", e1, e2))
		}
		lap("softness", scores)
		if cv != nil && !cvvdpSkipped(ctx) {
			if j, err := cv.Score(ctx, ref, dist); err == nil {
				scores["cvvdp"] = j["cvvdp"]
			} else {
				fail("cvvdp", err)
			}
			lap("cvvdp", scores)
		}
		return scores, nil
	}
}
