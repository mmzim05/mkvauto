package profile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// The final encode (#128): the film is cut at the scene cuts into chunks;
// each chunk is denoised with its scene's filter and piped straight into the
// encoder (ffmpeg and the encoder, not HandBrake's filters), the chunks are
// joined, the film's audio and subtitles are muxed back, and the joined grain
// table is written into the result. The chunks of one film can run side by
// side (Parallel); a finished chunk is kept, so a restart goes on where it
// stopped.

// PickPreset returns the plan named want. want "" or "ask" returns ask=true:
// the owner chooses (a setting can fix it to "quality", "balanced" or "saver").
func PickPreset(plans []PresetPlan, want string) (plan PresetPlan, ask bool, err error) {
	if want == "" || want == "ask" {
		return PresetPlan{}, true, nil
	}
	for _, p := range plans {
		if p.Name == want {
			return p, false, nil
		}
	}
	return PresetPlan{}, false, fmt.Errorf("no preset %q (have %s)", want, presetNames(plans))
}

func presetNames(plans []PresetPlan) string {
	var n []string
	for _, p := range plans {
		n = append(n, p.Name)
	}
	return strings.Join(n, ", ")
}

// Chunk is one scene's share of the film: whole frames, so the chunks join
// without a gap or a repeated frame.
type Chunk struct {
	Scene  int
	First  int // first frame
	Frames int
}

// ChunkFrames turns scene start times into whole-frame chunks covering
// every frame exactly once: a scene starts at its start time's nearest
// frame; the last chunk runs to total.
func ChunkFrames(scenes []PassScene, fps float64, total int) ([]Chunk, error) {
	if len(scenes) == 0 || fps <= 0 || total <= 0 {
		return nil, errors.New("no scenes, frame rate or frames")
	}
	var chunks []Chunk
	for i, s := range scenes {
		first := int(math.Round(s.Start * fps))
		if i == 0 {
			first = 0
		}
		first = min(first, total)
		if n := len(chunks); n > 0 {
			if first <= chunks[n-1].First { // two scenes in one frame: the earlier keeps it
				continue
			}
			chunks[n-1].Frames = first - chunks[n-1].First
		}
		chunks = append(chunks, Chunk{Scene: s.ID, First: first})
	}
	chunks[len(chunks)-1].Frames = total - chunks[len(chunks)-1].First
	if chunks[len(chunks)-1].Frames <= 0 {
		return nil, errors.New("the last scene has no frames")
	}
	return chunks, nil
}

// EncoderCommand is the encoder program and its arguments for a chunk:
// it reads y4m on stdin and writes the chunk to out.
type EncoderCommand func(crf int, out string) []string

// SvtAv1App builds SvtAv1EncApp's command line (the program from the PATH,
// or app): CRF per scene, preset, film-grain 0 (grain comes from the table),
// further parameters from the screening as --name value.
func SvtAv1App(app string, preset int, extra map[string]string) EncoderCommand {
	if app == "" {
		app = "SvtAv1EncApp"
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return func(crf int, out string) []string {
		args := []string{app, "-i", "stdin", "--crf", fmt.Sprint(crf), "--preset", fmt.Sprint(preset),
			"--film-grain", "0", "--input-depth", "10", "-b", out}
		for _, k := range keys {
			args = append(args, "--"+k, extra[k])
		}
		return args
	}
}

// PipeFrames is PipeChunk for whole frames: frames frames from frame first
// of src's first video stream (fps is its frame rate), through filter, into
// encoder, as 10-bit y4m.
func PipeFrames(ctx context.Context, src string, first, frames int, fps float64, filter string, encoder []string) error {
	if len(encoder) == 0 {
		return errors.New("no encoder command")
	}
	// start a quarter frame early so the seek lands on the wanted frame
	start := math.Max(0, (float64(first)-0.25)/fps)
	opts, filter := hwFilter(filter)
	vf := "format=yuv420p10le"
	if filter != "" {
		vf = filter + "," + vf
	}
	args := append([]string{"-nostdin", "-v", "error"}, opts...)
	args = append(args, "-ss", g(start), "-i", src,
		"-frames:v", fmt.Sprint(frames), "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", vf,
		"-strict", "-1", "-f", "yuv4mpegpipe", "-")
	return pipeCommands(ctx, args, encoder)
}

// FinalSpec is what the final encode needs.
type FinalSpec struct {
	Src     string
	WorkDir string
	FPS     float64
	Frames  int // video frames of Src
	Scenes  []PassScene
	// CRF and Filter are per scene, by scene ID; a missing filter leaves the
	// scene undenoised.
	CRF    map[int]int
	Filter map[int]string
	Encode EncoderCommand
	// Parallel is how many chunks encode at once (default 1).
	Parallel int
	// Progress is told chunks done and total.
	Progress func(done, total int)
}

// EncodeChunks encodes every chunk to WorkDir/chunk-NNNN.ivf and returns
// the paths in film order. A chunk whose file and ".done" marker exist is
// skipped (restart). It stops at the first failure and says which chunk.
func EncodeChunks(ctx context.Context, s FinalSpec) ([]string, error) {
	chunks, err := ChunkFrames(s.Scenes, s.FPS, s.Frames)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.WorkDir, 0o755); err != nil {
		return nil, err
	}
	par := max(s.Parallel, 1)
	paths := make([]string, len(chunks))
	var mu sync.Mutex
	var wg sync.WaitGroup
	var first error
	done := 0
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, par)
	for i, c := range chunks {
		paths[i] = filepath.Join(s.WorkDir, fmt.Sprintf("chunk-%04d.ivf", c.Scene))
		wg.Add(1)
		go func(i int, c Chunk) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			marker := paths[i] + ".done"
			// the marker holds what the chunk was made with: a chunk of another
			// CRF, filter or position is made again
			made := fmt.Sprintf("crf %d filter %q first %d frames %d", s.CRF[c.Scene], s.Filter[c.Scene], c.First, c.Frames)
			if b, err := os.ReadFile(marker); err != nil || string(b) != made {
				crf, ok := s.CRF[c.Scene]
				if !ok {
					mu.Lock()
					first = errors.Join(first, fmt.Errorf("scene %d has no CRF", c.Scene))
					mu.Unlock()
					cancel()
					return
				}
				part := paths[i] + ".part"
				cmd := s.Encode(crf, part)
				if err := PipeFrames(ctx, s.Src, c.First, c.Frames, s.FPS, s.Filter[c.Scene], cmd); err != nil {
					mu.Lock()
					first = errors.Join(first, fmt.Errorf("chunk of scene %d: %w", c.Scene, err))
					mu.Unlock()
					os.Remove(part)
					cancel()
					return
				}
				if err := os.Rename(part, paths[i]); err == nil {
					err = os.WriteFile(marker, []byte(made), 0o644)
				}
			}
			mu.Lock()
			done++
			if s.Progress != nil {
				s.Progress(done, len(chunks))
			}
			mu.Unlock()
		}(i, c)
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return paths, nil
}

// JoinChunks joins the chunks with ffmpeg's concat demuxer (stream copy)
// and muxes src's audio, subtitles and chapters back, into out.
func JoinChunks(ctx context.Context, chunks []string, src, out string) error {
	list := out + ".concat.txt"
	defer os.Remove(list)
	var b strings.Builder
	for _, c := range chunks {
		abs, err := filepath.Abs(c)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "file '%s'\n", strings.ReplaceAll(abs, "'", `'\''`))
	}
	if err := os.WriteFile(list, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if o, err := run(ctx, encodeTimeout, "ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "concat", "-safe", "0",
		"-i", list, "-i", src, "-map", "0:v:0", "-map", "1", "-map", "-1:v", "-map_chapters", "1",
		"-c", "copy", out); err != nil {
		return fmt.Errorf("join chunks: %w: %s", err, o)
	}
	return nil
}

// WriteFilmGrain writes the joined table into the finished film (grav1synth
// rewrites the headers, fast), replacing the file.
func WriteFilmGrain(ctx context.Context, grav1synth, film, table string) error {
	tmp := strings.TrimSuffix(film, filepath.Ext(film)) + ".grain-tmp" + filepath.Ext(film)
	if err := applyGrainTable(ctx, grav1synth, film, tmp, table); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, film)
}

// CheckGrainShown checks the film plays with grain at each of at, times the
// tuning gave grain: the film's table must give the frame there a strength,
// and the frame must decode differently with the grain synthesis on and off
// (#132).
func CheckGrainShown(ctx context.Context, film, table string, at []float64) error {
	for _, t := range at {
		strength, err := grainStrengthAt(table, t)
		if err != nil {
			return err
		}
		if strength <= 0 {
			return fmt.Errorf("the film's grain table gives no grain at %g s, where the tuning gave its scene grain", t)
		}
		decode := func(grain bool) ([]byte, error) {
			args := []string{"-nostdin", "-v", "error"}
			if !grain {
				args = append(args, "-export_side_data", "film_grain")
			}
			args = append(args, "-ss", g(t), "-i", film, "-map", "0:v:0", "-frames:v", "1",
				"-f", "rawvideo", "-pix_fmt", "gray", "-")
			return run(ctx, encodeTimeout, "ffmpeg", args...)
		}
		on, err := decode(true)
		if err != nil {
			return fmt.Errorf("grain check at %g s: %w", t, err)
		}
		off, err := decode(false)
		if err != nil {
			return fmt.Errorf("grain check at %g s: %w", t, err)
		}
		if len(on) == 0 || bytes.Equal(on, off) {
			return fmt.Errorf("the film plays without grain at %g s, where its table gives strength %.0f", t, strength)
		}
	}
	return nil
}

// SpotCheck is the end-to-end check of one stretch of the finished film
// against the original: the standard scores, the grain (the share of the
// original's grain the film has back, and the fit loss) and the detail loss.
type SpotCheck struct {
	At         float64            `json:"at"`
	Scores     map[string]float64 `json:"scores"`
	GrainRatio float64            `json:"grain_ratio"`
	GrainLoss  float64            `json:"grain_loss"`
	DetailLoss float64            `json:"detail_loss"`
}

// EndToEndCheck cuts seconds-long stretches at each of at from raw and
// from final (decoded with the grain applied) and measures them. It reports;
// it does not judge: the film is denoised on purpose, so the scores against
// the original are the cost of the saving, not a pass mark. score may be nil
// (VMAFScore is used).
func EndToEndCheck(ctx context.Context, raw, final, workDir string, at []float64, seconds float64, score ScoreFunc) ([]SpotCheck, error) {
	if score == nil {
		score = VMAFScore
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	var out []SpotCheck
	for i, t := range at {
		cut := func(src, name string) (string, error) {
			p := filepath.Join(workDir, fmt.Sprintf("%s-%d.mkv", name, i))
			b, err := run(ctx, encodeTimeout, "ffmpeg", "-nostdin", "-v", "error", "-y", "-ss", g(t), "-i", src,
				"-t", g(seconds), "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", "setpts=N/FRAME_RATE/TB",
				"-c:v", "ffv1", "-level", "3", p)
			if err != nil {
				return "", fmt.Errorf("cut %s at %g s: %w: %s", name, t, err, b)
			}
			return p, nil
		}
		a, err := cut(raw, "raw")
		if err != nil {
			return out, err
		}
		b, err := cut(final, "final")
		if err != nil {
			return out, err
		}
		sc := SpotCheck{At: t}
		if sc.Scores, err = score(ctx, a, b); err != nil {
			return out, fmt.Errorf("score at %g s: %w", t, err)
		}
		diff, err := compareGrain(ctx, a, b, seconds, 4)
		if err != nil {
			return out, fmt.Errorf("grain at %g s: %w", t, err)
		}
		sc.GrainRatio, sc.GrainLoss = diff.ratio(), diff.loss()
		if sc.DetailLoss, err = DetailLoss(ctx, a, b); err != nil {
			return out, fmt.Errorf("detail at %g s: %w", t, err)
		}
		out = append(out, sc)
		os.Remove(a)
		os.Remove(b)
	}
	return out, nil
}
