package profile

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
)

// Phase 1 of the encoder tuning (#121, #124): a low-resolution pass over the
// whole film that cuts it into scenes, groups scenes that look alike and
// cuts one 4 s raw clip per scene. Later phases (denoise, encoder, grain)
// work on those clips and on the groups. It sees brightness and structure
// only (no colour, grain or fine detail), so it is cheap: the numbers that
// set its limits are in docs/tuning-history.md (#123).
const (
	passFPS    = 8   // sampled frames per second
	passWidth  = 128 // sampled frame size
	passHeight = 72
	// passCutMin and passCutRatio: a histogram step is a cut when it is over
	// passCutMin and over passCutRatio times the median step around it.
	passCutMin    = 0.2
	passCutRatio  = 3.0
	passCutWindow = 8 // samples each side for that median
	// passMerge: a shot joins the scene before it when its fingerprint is
	// closer than this to the scene's running average.
	passMerge = 0.25
	// passGroup: a scene joins a group when its fingerprint is closer than
	// this to the group's first scene.
	passGroup = 0.15
	// passMinScene is the shortest scene in seconds; shorter ones join the
	// neighbour they look most like.
	passMinScene = 4.0
	// passClip is the length of the clip cut from each scene.
	passClip    = 4.0
	clipTimeout = 10 * time.Minute
	// PassMinFree is the free space (bytes) a clip cut must leave on the
	// disk (#121: the free-space guard).
	PassMinFree = 50 << 30
)

// sampleFeat is one sampled frame: its brightness histogram (16 bins),
// the share of dark, mid and bright pixels, edge density, flat share, the
// mean change from the previous sample, and contrast (std) and mean.
type sampleFeat struct {
	hist                          [16]float64
	dark, mid, bright, edge, flat float64
	motion, contrast, mean        float64
}

// Fingerprint is what a shot or a scene looks like.
type Fingerprint struct {
	Hist [16]float64 `json:"hist"`
	// Vec is dark, mid and bright share, edge density, flat share, motion
	// and contrast, each scaled to 0..1.
	Vec [7]float64 `json:"vec"`
}

// Distance is half the histogram's L1 distance plus half the mean absolute
// difference of the other numbers; 0 is the same, 1 the most different.
func (a Fingerprint) Distance(b Fingerprint) float64 {
	h, v := 0.0, 0.0
	for i := range a.Hist {
		h += math.Abs(a.Hist[i] - b.Hist[i])
	}
	for i := range a.Vec {
		v += math.Abs(a.Vec[i] - b.Vec[i])
	}
	return 0.5*h + 0.5*v/float64(len(a.Vec))
}

// PassScene is a stretch of the film: every second of the film is in
// exactly one scene, and every scene is at least passMinScene seconds
// (unless the whole film is shorter).
type PassScene struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Group int     `json:"group"`
	// ClipAt is where the scene's 4 s clip starts: the window that looks
	// most like the whole scene.
	ClipAt float64     `json:"clip_at"`
	Clip   string      `json:"clip,omitempty"` // file name once cut
	Print  Fingerprint `json:"fingerprint"`
}

// PassGroup is scenes that look alike; Scenes are their IDs.
type PassGroup struct {
	ID     int         `json:"id"`
	Scenes []int       `json:"scenes"`
	Print  Fingerprint `json:"fingerprint"` // the first scene's
}

// MemberCheck lets a later measurement overrule the fingerprint: it is
// asked before a scene joins a group and returns false to keep it out
// (it then starts a group of its own). Nil accepts every scene.
type MemberCheck func(group PassGroup, leader, member PassScene) bool

// ScenePass is the result of phase 1.
type ScenePass struct {
	Duration float64     `json:"duration"`
	Scenes   []PassScene `json:"scenes"`
	Groups   []PassGroup `json:"groups"`
}

// ScenePassOptions are the optional parts of PassScenes.
type ScenePassOptions struct {
	MemberCheck MemberCheck
	// NoClips builds scenes and groups only (scenes.json, groups.json).
	NoClips bool
	// MinFree overrides PassMinFree (bytes); 0 keeps it.
	MinFree uint64
}

// PassScenes runs phase 1 on the film at path and writes scenes.json,
// groups.json and clips/scene-NNNN.mkv (FFV1, raw video) into dir.
func PassScenes(ctx context.Context, path, dir string, opt ScenePassOptions) (*ScenePass, error) {
	a, err := probe(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("scene pass: %w", err)
	}
	if pass := loadPass(dir, a.Duration, opt); pass != nil {
		return pass, nil // a restart: the pass of an earlier run is whole
	}
	feats, err := sampleFeatures(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("scene pass: %w", err)
	}
	pass, err := buildPass(feats, a.Duration, opt.MemberCheck)
	if err != nil {
		return nil, fmt.Errorf("scene pass: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if !opt.NoClips {
		if err := cutClips(ctx, path, dir, pass, opt.MinFree); err != nil {
			return pass, err
		}
	}
	if err := writePassFiles(dir, pass); err != nil {
		return pass, err
	}
	return pass, nil
}

// loadPass returns the pass an earlier run saved in dir when its scenes,
// groups and every clip are there, else nil (the pass is made again).
func loadPass(dir string, duration float64, opt ScenePassOptions) *ScenePass {
	if opt.NoClips {
		return nil
	}
	var pass ScenePass
	for name, v := range map[string]any{"scenes.json": &pass.Scenes, "groups.json": &pass.Groups} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || json.Unmarshal(b, v) != nil {
			return nil
		}
	}
	if len(pass.Scenes) == 0 || len(pass.Groups) == 0 {
		return nil
	}
	for _, sc := range pass.Scenes {
		if st, err := os.Stat(filepath.Join(dir, sc.Clip)); err != nil || st.Size() == 0 {
			return nil
		}
	}
	pass.Duration = duration
	return &pass
}

// savedPass is the scene pass saved in dir, for work without the film.
func savedPass(dir string) (*ScenePass, error) {
	pass := loadPass(dir, 0, ScenePassOptions{})
	if pass == nil {
		return nil, fmt.Errorf("%s: no whole scene pass (scenes.json, groups.json and every clip), and no film to make it from", dir)
	}
	pass.Duration = pass.Scenes[len(pass.Scenes)-1].End
	return pass, nil
}

func writePassFiles(dir string, pass *ScenePass) error {
	for name, v := range map[string]any{"scenes.json": pass.Scenes, "groups.json": pass.Groups} {
		data, err := json.MarshalIndent(v, "", " ")
		if err != nil {
			return err
		}
		if err := fsutil.WriteFileAtomic(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// sampleFeatures decodes the film at low resolution and measures every
// sampled frame.
func sampleFeatures(ctx context.Context, path string) ([]sampleFeat, error) {
	filter := fmt.Sprintf("fps=%d,scale=%d:%d:flags=area,format=gray", passFPS, passWidth, passHeight)
	cmd := command(ctx, "ffmpeg", "-nostdin", "-v", "error", "-skip_loop_filter", "all",
		"-i", path, "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", filter, "-f", "rawvideo", "-")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	reader := bufio.NewReaderSize(stdout, 1<<20)
	buf := make([]byte, passWidth*passHeight)
	var feats []sampleFeat
	var prev []byte
	for {
		if _, err := io.ReadFull(reader, buf); err != nil {
			break
		}
		feats = append(feats, frameFeat(buf, prev))
		prev = append(prev[:0], buf...)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	if len(feats) == 0 {
		return nil, fmt.Errorf("no frames decoded from %s", path)
	}
	return feats, nil
}

// frameFeat measures one gray frame; prev is the previous one (nil first).
func frameFeat(f, prev []byte) sampleFeat {
	var s sampleFeat
	n := float64(len(f))
	var sum, sq float64
	var edges, flats, cells float64
	for y := 0; y < passHeight; y++ {
		for x := 0; x < passWidth; x++ {
			v := f[y*passWidth+x]
			s.hist[v>>4]++
			sum += float64(v)
			sq += float64(v) * float64(v)
			switch {
			case v < 64:
				s.dark++
			case v < 192:
				s.mid++
			default:
				s.bright++
			}
			if prev != nil {
				s.motion += math.Abs(float64(v) - float64(prev[y*passWidth+x]))
			}
			if x < passWidth-1 && y < passHeight-1 {
				e := math.Abs(float64(v)-float64(f[y*passWidth+x+1])) +
					math.Abs(float64(v)-float64(f[(y+1)*passWidth+x]))
				cells++
				if e > 12 {
					edges++
				}
				if e < 3 {
					flats++
				}
			}
		}
	}
	for i := range s.hist {
		s.hist[i] /= n
	}
	s.dark, s.mid, s.bright = s.dark/n, s.mid/n, s.bright/n
	s.motion /= n
	s.edge, s.flat = edges/cells, flats/cells
	s.mean = sum / n
	s.contrast = math.Sqrt(math.Max(0, sq/n-s.mean*s.mean))
	return s
}

// histStep is the histogram distance between each sample and the next.
func histStep(feats []sampleFeat) []float64 {
	d := make([]float64, 0, len(feats))
	for i := 1; i < len(feats); i++ {
		sum := 0.0
		for b := range feats[i].hist {
			sum += math.Abs(feats[i].hist[b] - feats[i-1].hist[b])
		}
		d = append(d, 0.5*sum)
	}
	return d
}

// detectCuts returns the sample indexes where a new shot starts.
func detectCuts(feats []sampleFeat) []int {
	d := histStep(feats)
	var cuts []int
	for i, x := range d {
		lo, hi := max(0, i-passCutWindow), min(len(d), i+passCutWindow+1)
		if x > passCutMin && x > passCutRatio*(median(d[lo:hi])+0.01) {
			cuts = append(cuts, i+1)
		}
	}
	return cuts
}

// detectFades returns the sample indexes where a fade or dissolve ends a
// shot. FADE STEP, NOT BUILT: cuts only for now. The black-level rule and
// the dissolve rule both fired on dark scenes and pans in the test
// (docs/tuning-history.md, "fades and dissolves", #123); the open
// question is on #95. A rule that passes the by-eye check goes here and
// nowhere else.
func detectFades(feats []sampleFeat) []int { return nil }

// shotBounds are the sample indexes cutting the film into shots: 0, every
// cut and fade, and the sample count.
func shotBounds(feats []sampleFeat) []int {
	set := map[int]bool{0: true, len(feats): true}
	for _, c := range append(detectCuts(feats), detectFades(feats)...) {
		set[c] = true
	}
	var b []int
	for c := range set {
		b = append(b, c)
	}
	sort.Ints(b)
	return b
}

// fingerprintOf is what samples a..b (b not included) look like.
func fingerprintOf(feats []sampleFeat, a, b int) Fingerprint {
	var fp Fingerprint
	var motion []float64
	n := float64(b - a)
	for _, s := range feats[a:b] {
		for i := range fp.Hist {
			fp.Hist[i] += s.hist[i] / n
		}
		fp.Vec[0] += s.dark / n
		fp.Vec[1] += s.mid / n
		fp.Vec[2] += s.bright / n
		fp.Vec[3] += s.edge / n
		fp.Vec[4] += s.flat / n
		fp.Vec[6] += s.contrast / 64 / n
		motion = append(motion, s.motion)
	}
	if b-a > 1 { // the first sample of the film has no motion
		fp.Vec[5] = math.Min(median(motion)/20, 1)
	}
	return fp
}

// buildPass makes scenes and groups from the sampled frames. duration is
// the film's length in seconds (the last scene ends there).
func buildPass(feats []sampleFeat, duration float64, check MemberCheck) (*ScenePass, error) {
	if len(feats) == 0 {
		return nil, fmt.Errorf("no frames")
	}
	end := float64(len(feats)) / passFPS
	if duration > end {
		end = duration // the last frame's own length, container rounding
	}
	// Shots into scenes against the scene's running average.
	type span struct{ a, b int } // sample indexes
	bounds := shotBounds(feats)
	var spans []span
	var prints []Fingerprint
	for i := 0; i+1 < len(bounds); i++ {
		a, b := bounds[i], bounds[i+1]
		if a == b {
			continue
		}
		fp := fingerprintOf(feats, a, b)
		if n := len(spans); n > 0 && prints[n-1].Distance(fp) < passMerge {
			spans[n-1].b = b
			prints[n-1] = fingerprintOf(feats, spans[n-1].a, b)
			continue
		}
		spans = append(spans, span{a, b})
		prints = append(prints, fp)
	}
	// Scenes under the minimum join the neighbour they look most like,
	// shortest first, until none is left (or only one scene remains).
	minSamples := int(math.Ceil(passMinScene * passFPS))
	for len(spans) > 1 {
		short := -1
		for i, s := range spans {
			if s.b-s.a < minSamples && (short < 0 || s.b-s.a < spans[short].b-spans[short].a) {
				short = i
			}
		}
		if short < 0 {
			break
		}
		into := short - 1
		if short == 0 || (short+1 < len(spans) &&
			prints[short+1].Distance(prints[short]) < prints[short-1].Distance(prints[short])) {
			into = short + 1
		}
		lo, hi := min(into, short), max(into, short)
		spans[lo].b = spans[hi].b
		prints[lo] = fingerprintOf(feats, spans[lo].a, spans[lo].b)
		spans = append(spans[:hi], spans[hi+1:]...)
		prints = append(prints[:hi], prints[hi+1:]...)
	}
	pass := &ScenePass{Duration: end}
	for i, s := range spans {
		sc := PassScene{ID: i + 1, Start: float64(s.a) / passFPS, End: float64(s.b) / passFPS,
			Print: prints[i]}
		if i == len(spans)-1 {
			sc.End = end
		}
		sc.ClipAt = clipStart(feats, s.a, s.b, prints[i], sc.Start, sc.End)
		pass.Scenes = append(pass.Scenes, sc)
	}
	groupScenes(pass, check)
	return pass, nil
}

// clipStart is the start (seconds) of the passClip-long window, one second
// apart, whose fingerprint is closest to the scene's; a scene shorter than
// the clip gets its own start.
func clipStart(feats []sampleFeat, a, b int, scene Fingerprint, start, end float64) float64 {
	win := int(passClip * passFPS)
	if b-a <= win || end-start <= passClip {
		return start
	}
	best, bestAt := math.Inf(1), a
	for at := a; at+win <= b; at += passFPS {
		if d := fingerprintOf(feats, at, at+win).Distance(scene); d < best {
			best, bestAt = d, at
		}
	}
	return math.Min(float64(bestAt)/passFPS, end-passClip)
}

// groupScenes puts scenes in time order into groups by leader clustering:
// a scene joins the first group whose first scene is closer than passGroup
// (and that check accepts), else it starts a group.
func groupScenes(pass *ScenePass, check MemberCheck) {
	for i := range pass.Scenes {
		sc := &pass.Scenes[i]
		joined := false
		for g := range pass.Groups {
			grp := &pass.Groups[g]
			if grp.Print.Distance(sc.Print) >= passGroup {
				continue
			}
			if check != nil && !check(*grp, pass.Scenes[grp.Scenes[0]-1], *sc) {
				continue
			}
			grp.Scenes = append(grp.Scenes, sc.ID)
			sc.Group = grp.ID
			joined = true
			break
		}
		if !joined {
			id := len(pass.Groups) + 1
			pass.Groups = append(pass.Groups, PassGroup{ID: id, Scenes: []int{sc.ID}, Print: sc.Print})
			sc.Group = id
		}
	}
}

// subset is the pass with only the given groups and their scenes (the
// groups and scenes keep their ids and order).
func (p *ScenePass) subset(groups []int) *ScenePass {
	keep := map[int]bool{}
	for _, g := range groups {
		keep[g] = true
	}
	out := *p
	out.Groups, out.Scenes = nil, nil
	for _, g := range p.Groups {
		if keep[g.ID] {
			out.Groups = append(out.Groups, g)
		}
	}
	for _, sc := range p.Scenes {
		if keep[sc.Group] {
			out.Scenes = append(out.Scenes, sc)
		}
	}
	return &out
}

// freeBytes is the free space on the disk holding dir.
func freeBytes(dir string) (uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return 0, err
	}
	return fs.Bavail * uint64(fs.Bsize), nil
}

// cutClips cuts each scene's clip as FFV1 (raw video only) into
// dir/clips. It stops with an error when the disk would drop under the
// free-space guard; clips already cut stay.
func cutClips(ctx context.Context, path, dir string, pass *ScenePass, minFree uint64) error {
	if minFree == 0 {
		minFree = PassMinFree
	}
	clips := filepath.Join(dir, "clips")
	if err := os.MkdirAll(clips, 0o755); err != nil {
		return err
	}
	for i := range pass.Scenes {
		sc := &pass.Scenes[i]
		free, err := freeBytes(clips)
		if err != nil {
			return fmt.Errorf("free space of %s: %w", clips, err)
		}
		if free < minFree {
			return fmt.Errorf("scene pass stopped at scene %d of %d: %d GB free, the guard is %d GB",
				sc.ID, len(pass.Scenes), free>>30, minFree>>30)
		}
		name := fmt.Sprintf("scene-%04d.mkv", sc.ID)
		part := filepath.Join(clips, "."+name+".part.mkv")
		out, err := run(ctx, clipTimeout, "ffmpeg", "-nostdin", "-v", "error", "-y",
			"-ss", fmt.Sprintf("%.3f", sc.ClipAt), "-i", path, "-t", fmt.Sprintf("%g", passClip),
			"-map", "0:v:0", "-an", "-sn", "-dn", "-c:v", "ffv1", "-level", "3", part)
		if err != nil {
			os.Remove(part)
			return fmt.Errorf("cut clip of scene %d: %w: %s", sc.ID, err, out)
		}
		if err := os.Rename(part, filepath.Join(clips, name)); err != nil {
			return err
		}
		sc.Clip = filepath.Join("clips", name)
	}
	return nil
}
