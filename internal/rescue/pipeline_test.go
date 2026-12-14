package rescue

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// discRunner stands in for the programs that need a disc (ddrescue, 7z,
// makemkvcon); ffmpeg and ffprobe on mkv files are real. In the fake
// stream one unit is 10 s long and unit n starts at 10n s.
type discRunner struct {
	t       *testing.T
	units   int
	zero    []int
	calls   []string
	ripped  int
	badRips map[int]bool
	// retries counts the retry passes; holdRetry makes one run until it is
	// stopped, as ddrescue does while the drive keeps failing; cleanMap
	// makes the first pass read the whole disc.
	retries   int
	holdRetry bool
	cleanMap  bool
	// slowPass makes the first pass last this long; decodeNoise makes
	// every decode check of a join print two error lines.
	slowPass    time.Duration
	decodeNoise bool
	// slowKey makes the backup write discatt.dat and then run on, as
	// MakeMKV does until it is stopped.
	slowKey bool
}

func (d *discRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	d.calls = append(d.calls, name)
	if name == "makemkvcon" && args[1] == "backup" && d.slowKey {
		return nil, d.slowBackup(ctx, args)
	}
	switch name {
	case "ddrescue":
		return nil, d.ddrescue(ctx, args)
	case "7z":
		return nil, d.sevenZip(args)
	case "makemkvcon":
		return nil, d.makemkv(args)
	case "ffmpeg":
		if d.decodeNoise && slices.Contains(args, "null") {
			return []byte("error one\nerror two\n"), nil
		}
	}
	return ExecRunner{}.Run(ctx, name, args...)
}

func (d *discRunner) ddrescue(ctx context.Context, args []string) error {
	image, mapFile := args[len(args)-2], args[len(args)-1]
	if err := os.WriteFile(image, []byte("image"), 0o644); err != nil {
		return err
	}
	if !slices.Contains(args, "-d") {
		time.Sleep(d.slowPass)
	}
	text := "# Mapfile\n0x1000 + 1\n# pos size status\n0x0 0x800 +\n0x800 0x800 -\n"
	if d.cleanMap {
		text = "# Mapfile\n0x1000 + 1\n# pos size status\n0x0 0x1000 +\n"
	}
	if slices.Contains(args, "-d") {
		d.retries++
		if d.holdRetry {
			// The retry pass gets part of the bad area before it is stopped.
			text = "# Mapfile\n0x1000 + 1\n# pos size status\n0x0 0xC00 +\n0xC00 0x400 -\n"
			if err := os.WriteFile(mapFile, []byte(text), 0o644); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
	}
	return os.WriteFile(mapFile, []byte(text), 0o644)
}

func (d *discRunner) sevenZip(args []string) error {
	root := strings.TrimPrefix(args[2], "-o")
	data := numberedStream(d.t, d.units, d.zero...)
	stream := filepath.Join(root, "BDMV", "STREAM")
	for _, dir := range []string{stream, filepath.Join(root, "AACS", "DUPLICATE")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := os.Rename(data, filepath.Join(stream, "00800.m2ts")); err != nil {
		return err
	}
	for _, table := range []string{"AACS/ContentHash001.tbl", "AACS/DUPLICATE/ContentHash001.tbl", "AACS/Unit_Key_RO.inf"} {
		if err := os.WriteFile(filepath.Join(root, table), []byte("x"), 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(stream, "00001.m2ts"), []byte("menu"), 0o644); err != nil {
		return err
	}
	return d.writeClipInfo(filepath.Join(root, "BDMV", "CLIPINF"))
}

// writeClipInfo writes the film's entry points: one at the start of each
// unit, which is 32 source packets and 10 s. The film starts at 5 s on the
// clip's clock. The playlist has chapters at 5 s, 30 s and 90 s.
func (d *discRunner) writeClipInfo(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var points []EntryPoint
	for unit := 0; unit < d.units; unit++ {
		points = append(points, EntryPoint{Time: float64(unit*10 + 5), SPN: uint32(unit * 32)})
	}
	if err := os.WriteFile(filepath.Join(dir, "00800.clpi"), buildClip(points), 0o644); err != nil {
		return err
	}
	marks := []mark{{kind: 1, time: 5}, {kind: 1, time: 30}, {kind: 1, time: 90}}
	playlist := buildPlaylist([]string{"00800"}, marks)
	if err := os.MkdirAll(filepath.Join(dir, "..", "PLAYLIST"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "..", "PLAYLIST", "00800.mpls"), playlist, 0o644)
}

// makemkv writes discatt.dat for a backup, and for a rip an mkv as long as
// the segment (10 s a unit) with an extra French track on every other one.
func (d *discRunner) makemkv(args []string) error {
	if args[1] == "backup" {
		return os.WriteFile(filepath.Join(args[len(args)-1], "discatt.dat"), []byte("key"), 0o644)
	}
	d.ripped++
	if d.badRips[d.ripped] {
		return fmt.Errorf("fake MakeMKV: 0 titles saved")
	}
	folder := strings.TrimPrefix(args[len(args)-3], "file:")
	info, err := os.Stat(filepath.Join(folder, "BDMV", "STREAM", "00800.m2ts"))
	if err != nil {
		return err
	}
	seconds := info.Size() / UnitSize * 10
	// The last caption outlasts the film, as on a disc: it stretches the
	// container's duration past the picture's.
	captions := filepath.Join(d.t.TempDir(), "captions.srt")
	cue := fmt.Sprintf("1\n00:00:01,000 --> 00:00:02,000\nhi\n\n2\n00:00:%02d,000 --> 00:00:%02d,000\nbye\n",
		seconds+2, seconds+4)
	if err := os.WriteFile(captions, []byte(cue), 0o644); err != nil {
		return err
	}
	cmd := []string{"-y", "-v", "error", "-f", "lavfi", "-i",
		fmt.Sprintf("testsrc=size=32x32:rate=2:duration=%d", seconds),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=duration=%d", seconds),
		"-i", captions, "-map", "0", "-map", "1", "-map", "2", "-c:s", "srt"}
	if d.ripped%2 == 1 {
		cmd = append(cmd, "-map", "1", "-metadata:s:a:1", "language=fra")
	}
	cmd = append(cmd, "-metadata:s:a:0", "language=eng", "-c:v", "mpeg4", "-g", "2",
		"-c:a", "ac3", filepath.Join(args[len(args)-1], "title_t00.mkv"))
	return exec.Command("ffmpeg", cmd...).Run()
}

// slowBackup writes discatt.dat and then runs until it is stopped.
func (d *discRunner) slowBackup(ctx context.Context, args []string) error {
	key := filepath.Join(args[len(args)-1], "discatt.dat")
	if err := os.WriteFile(key, []byte("key"), 0o644); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// near allows for the audio frames the fake mkv files are rounded to.
func near(got, want float64) bool { return math.Abs(got-want) < 0.05 }

func newPlan(t *testing.T) Plan {
	t.Helper()
	dir := t.TempDir()
	return Plan{Device: "/dev/sr9", Dir: filepath.Join(dir, "work"), Title: 4,
		Output: filepath.Join(dir, "film.mkv")}
}

func requireFFmpeg(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
}

func TestRunJoinsTheCleanStretchesAndReportsTheGaps(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Disc.Rescued() != 50 {
		t.Fatalf("disc rescued %v%%; want 50%%", result.Disc.Rescued())
	}
	if len(result.Parts.Segments) != 3 {
		t.Fatalf("segments %v; want 3", result.Parts.Segments)
	}
	want := []Gap{{DiscAt: 35, JoinedAt: 30, Lost: 20}, {DiscAt: 95, JoinedAt: 70, Lost: 10}}
	if len(result.Gaps.Gaps) != 2 {
		t.Fatalf("gaps %v; want %v", result.Gaps.Gaps, want)
	}
	for i, gap := range result.Gaps.Gaps {
		if !near(gap.DiscAt, want[i].DiscAt) || !near(gap.JoinedAt, want[i].JoinedAt) ||
			!near(gap.Lost, want[i].Lost) {
			t.Fatalf("gap %d is %v; want %v", i, gap, want[i])
		}
	}
	if !near(result.Gaps.Lost, 30) {
		t.Fatalf("lost %v s; want 30", result.Gaps.Lost)
	}
}

func TestRunJoinsToOneFileWithTheCommonTracks(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	if _, err := Run(context.Background(), plan, runner, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries",
		"stream=codec_type", "-of", "csv=p=0", plan.Output).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(out))
	if len(got) != 3 || got[0] != "video" || got[1] != "audio" || got[2] != "subtitle" {
		t.Fatalf("tracks %v; want video, the one audio every segment has, subtitle", got)
	}
}

func TestRunMovesTheHashTablesAside(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	if _, err := Run(context.Background(), plan, runner, nil); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"AACS/ContentHash001.tbl", "AACS/DUPLICATE/ContentHash001.tbl"} {
		if _, err := os.Stat(filepath.Join(plan.Dir, "backup", table)); err == nil {
			t.Errorf("%s is still in the backup folder", table)
		}
		if _, err := os.Stat(filepath.Join(plan.Dir, "hash-off", table)); err != nil {
			t.Errorf("%s was not kept aside: %v", table, err)
		}
	}
	key := filepath.Join(plan.Dir, "backup", "AACS", "Unit_Key_RO.inf")
	if _, err := os.Stat(key); err != nil {
		t.Errorf("the unit key file must stay: %v", err)
	}
}

func TestRunCountsASegmentMakeMKVCannotRipAsLost(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, badRips: map[int]bool{2: true}}
	plan := newPlan(t)
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Failed) != 1 || len(result.Warnings) != 1 {
		t.Fatalf("failed %v warnings %v; want one of each", result.Failed, result.Warnings)
	}
	// Units 3 to 9 are now one gap: 30 s to 100 s.
	if !near(result.Gaps.Lost, 70) {
		t.Fatalf("lost %v s; want 70", result.Gaps.Lost)
	}
}

func TestRunOfAStreamWithNoDamageStops(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 4}
	_, err := Run(context.Background(), newPlan(t), runner, nil)
	if !errors.Is(err, ErrNoDamage) {
		t.Fatalf("error %v; want ErrNoDamage", err)
	}
}

func TestRunStopsMakeMKVsBackupOnceTheKeyFileExists(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, slowKey: true}
	plan := newPlan(t)
	if _, err := Run(context.Background(), plan, runner, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plan.Dir, "backup", "discatt.dat")); err != nil {
		t.Fatal(err)
	}
}

// A caption that outlasts the picture must not open a hole at the join.
func TestRunJoinsWithoutHolesWhenCaptionsOutlastThePicture(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "packet=pts_time", "-of", "csv=p=0", plan.Output).Output()
	if err != nil {
		t.Fatal(err)
	}
	times := strings.Fields(string(out))
	last, err := strconv.ParseFloat(times[len(times)-1], 64)
	if err != nil {
		t.Fatal(err)
	}
	// The film is 30 + 40 + 20 s of picture at 2 frames a second.
	if last < 89 || last > 90 {
		t.Fatalf("the picture ends at %v s; want about 89.5 with no holes (%v lost)",
			last, result.Gaps.Lost)
	}
}

func TestRunRetriesTheBadAreasForTheTimeAllowed(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, holdRetry: true}
	plan := newPlan(t)
	plan.RetrySeconds = 1
	started := time.Now()
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner.retries != 1 || time.Since(started) < time.Second {
		t.Fatalf("%d retry passes in %v; want one that ran for the second allowed",
			runner.retries, time.Since(started))
	}
	if got := result.Disc.Rescued(); got != 75 {
		t.Fatalf("rescued %v%%; want the 75%% the map held when the retry stopped", got)
	}
}

func TestRunSkipsTheRetryWhenTheWholeDiscWasRead(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, cleanMap: true}
	plan := newPlan(t)
	plan.RetrySeconds = 60
	if _, err := Run(context.Background(), plan, runner, nil); err != nil {
		t.Fatal(err)
	}
	if runner.retries != 0 {
		t.Fatalf("%d retry passes; want none", runner.retries)
	}
}

func TestRunStopsWhenTheUserCancelsDuringTheRetry(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, holdRetry: true}
	plan := newPlan(t)
	plan.RetrySeconds = 60
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, plan, runner, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v; want the cancellation", err)
	}
}

func TestRunNamesTheFilmTimeChapterAndSizeOfEachGap(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, decodeNoise: true}
	result, err := Run(context.Background(), newPlan(t), runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The film starts at 5 s on the clip's clock, so 35 s there is 30 s in
	// the film. Chapter 2 starts at 30 s and chapter 3 at 90 s.
	want := []struct {
		filmAt  float64
		chapter int
		bytes   int64
	}{{30, 2, 2 * UnitSize}, {90, 3, UnitSize}}
	for i, gap := range result.Gaps.Gaps {
		if !near(gap.FilmAt, want[i].filmAt) || gap.Chapter != want[i].chapter ||
			gap.Bytes != want[i].bytes || gap.DecodeErrors != 2 {
			t.Fatalf("gap %d is %+v; want film time %v, chapter %d, %d bytes, 2 decode errors",
				i, gap, want[i].filmAt, want[i].chapter, want[i].bytes)
		}
	}
}

func TestRunListsTheTracksOnlySomeSegmentsHave(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	result, err := Run(context.Background(), newPlan(t), runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "audio ac3 fra: in 2 of 3 segments"
	if len(result.Dropped) != 1 || result.Dropped[0] != want {
		t.Fatalf("dropped %q; want [%q]", result.Dropped, want)
	}
}

func TestRunTimesEachPassAndSamplesTheMap(t *testing.T) {
	requireFFmpeg(t)
	old := mapInterval
	mapInterval = 20 * time.Millisecond
	defer func() { mapInterval = old }()
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}, holdRetry: true,
		slowPass: 150 * time.Millisecond}
	plan := newPlan(t)
	plan.RetrySeconds = 1
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Passes) != 2 || result.Passes[0].Name != "first pass" ||
		result.Passes[1].Name != "retry" || result.Passes[0].Seconds < 0.15 ||
		result.Passes[1].Seconds < 1 {
		t.Fatalf("passes %+v; want a first pass of 0.15 s or more and a retry of 1 s", result.Passes)
	}
	if len(result.Samples) < 3 {
		t.Fatalf("samples %+v; want the map sampled while ddrescue ran", result.Samples)
	}
	for i := 1; i < len(result.Samples); i++ {
		if result.Samples[i].Seconds <= result.Samples[i-1].Seconds {
			t.Fatalf("samples %+v; want them in time order", result.Samples)
		}
	}
}
