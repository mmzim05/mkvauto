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
	// units2 makes the film play a second clip, 00801, of that many units
	// with the zero units zero2; its clock starts at 1000 s.
	units2 int
	zero2  []int
	// titles are the MakeMKV titles the rips were asked for.
	titles []string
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
	if d.units2 > 0 {
		second := numberedStream(d.t, d.units2, d.zero2...)
		if err := os.Rename(second, filepath.Join(stream, "00801.m2ts")); err != nil {
			return err
		}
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
	if d.units2 > 0 {
		playlist, err := d.writeSecondClip(dir)
		if err != nil {
			return err
		}
		return d.writePlaylist(dir, playlist)
	}
	return d.writePlaylist(dir, playlist)
}

func (d *discRunner) writePlaylist(clipInfo string, playlist []byte) error {
	if err := os.MkdirAll(filepath.Join(clipInfo, "..", "PLAYLIST"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(clipInfo, "..", "PLAYLIST", "00800.mpls"), playlist, 0o644)
}

// writeSecondClip writes the entry points of clip 00801, whose clock starts
// at 1000 s, and returns a playlist of both clips: 00800 plays from 5 s for
// its whole length, 00801 from 1000 s. Chapters are at the first clip's 5 s
// and 60 s and the second's 1030 s.
func (d *discRunner) writeSecondClip(dir string) ([]byte, error) {
	var points []EntryPoint
	for unit := 0; unit < d.units2; unit++ {
		points = append(points, EntryPoint{Time: float64(1000 + unit*10), SPN: uint32(unit * 32)})
	}
	if err := os.WriteFile(filepath.Join(dir, "00801.clpi"), buildClip(points), 0o644); err != nil {
		return nil, err
	}
	items := []PlayItem{{Clip: "00800", In: 5, Out: float64(d.units*10 + 5)},
		{Clip: "00801", In: 1000, Out: float64(1000 + d.units2*10)}}
	marks := []mark{{kind: 1, item: 0, time: 5}, {kind: 1, item: 0, time: 60},
		{kind: 1, item: 1, time: 1030}}
	return buildTimedPlaylist(items, marks), nil
}

// makemkv writes discatt.dat for a backup, and for a rip an mkv as long as
// the segment (10 s a unit) with an extra French track on every other one.
func (d *discRunner) makemkv(args []string) error {
	if args[1] == "backup" {
		return os.WriteFile(filepath.Join(args[len(args)-1], "discatt.dat"), []byte("key"), 0o644)
	}
	d.ripped++
	d.titles = append(d.titles, args[len(args)-2])
	if d.badRips[d.ripped] {
		return fmt.Errorf("fake MakeMKV: 0 titles saved")
	}
	folder := strings.TrimPrefix(args[len(args)-3], "file:")
	clip, err := d.ripClip(folder, args[len(args)-2])
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(folder, "BDMV", "STREAM", clip+".m2ts"))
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

// ripClip is the clip MakeMKV rips from a folder as title: the one clip a
// cut-down playlist plays (it is then the folder's only title, 0), else the
// film's first clip.
func (d *discRunner) ripClip(folder, title string) (string, error) {
	if d.units2 == 0 {
		return "00800", nil
	}
	data, err := os.ReadFile(filepath.Join(folder, "BDMV", "PLAYLIST", "00800.mpls"))
	if err != nil {
		return "", err
	}
	items, err := ParsePlayItems(data)
	if err != nil || len(items) != 1 || title != "0" {
		return "", fmt.Errorf("fake MakeMKV: title %s of %d play items (%v)", title, len(items), err)
	}
	return items[0].Clip, nil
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
	if len(result.Streams[0].Parts.Segments) != 3 {
		t.Fatalf("segments %v; want 3", result.Streams[0].Parts.Segments)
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

// twoClipPlan is newPlan for a film that plays clips 00800 and 00801.
func twoClipPlan(t *testing.T) Plan {
	plan := newPlan(t)
	plan.Playlist = "00800.mpls"
	return plan
}

func TestRunRecoversEveryDamagedClipOfAFilmThatPlaysSeveral(t *testing.T) {
	requireFFmpeg(t)
	// Clip 00800 is 12 units (120 s) with unit 4 lost, 00801 is 6 units
	// (60 s) with unit 2 lost. On the playlist's timeline the second clip
	// starts at 120 s.
	runner := &discRunner{t: t, units: 12, zero: []int{4}, units2: 6, zero2: []int{2}}
	result, err := Run(context.Background(), twoClipPlan(t), runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 2 || result.Streams[0].Clip != "00800" ||
		result.Streams[1].Clip != "00801" {
		t.Fatalf("streams %+v; want both clips of the playlist", result.Streams)
	}
	if runner.ripped != 4 {
		t.Fatalf("%d rips; want 2 clean stretches of each clip", runner.ripped)
	}
	want := []struct {
		discAt, lost float64
		chapter      int
	}{{40, 10, 1}, {140, 10, 2}}
	gaps := result.Gaps.Gaps
	if len(gaps) != 2 {
		t.Fatalf("gaps %+v; want one inside each clip, none at their join", gaps)
	}
	for i, gap := range gaps {
		if !near(gap.DiscAt, want[i].discAt) || !near(gap.Lost, want[i].lost) ||
			gap.Chapter != want[i].chapter || gap.Bytes != UnitSize {
			t.Fatalf("gap %d is %+v; want at %v s, %v s lost, chapter %d, %d bytes",
				i, gap, want[i].discAt, want[i].lost, want[i].chapter, UnitSize)
		}
	}
	if !near(result.Gaps.Lost, 20) || !near(result.Gaps.Length, 180) ||
		!near(result.Gaps.JoinedLength, 160) {
		t.Fatalf("lost %v of %v s, joined %v; want 20 of 180, 160 left",
			result.Gaps.Lost, result.Gaps.Length, result.Gaps.JoinedLength)
	}
	// The last caption of the fake files outlasts the picture by 4 s.
	if got := probeDuration(t, result.Joined); got < 160 || got > 165 {
		t.Fatalf("joined film is %v s; want the 160 s of picture", got)
	}
}

func TestRunRipsAClipWithNoDamageAsOneStretch(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{4}, units2: 6}
	result, err := Run(context.Background(), twoClipPlan(t), runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runner.ripped != 3 {
		t.Fatalf("%d rips; want 2 for the damaged clip and 1 for the clean one", runner.ripped)
	}
	second := result.Streams[1]
	if len(second.Damage) != 0 || len(second.Parts.Segments) != 1 ||
		second.Parts.Segments[0].Path != second.File {
		t.Fatalf("clean clip %+v; want its own stream file as the one stretch", second)
	}
	if len(result.Gaps.Gaps) != 1 || !near(result.Gaps.Lost, 10) {
		t.Fatalf("gaps %+v; want the one inside the first clip", result.Gaps.Gaps)
	}
}

func TestRunNoticesDamageInTheSecondClipOnly(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, units2: 6, zero2: []int{3}}
	result, err := Run(context.Background(), twoClipPlan(t), runner, nil)
	if err != nil {
		t.Fatalf("a film whose first clip is clean was refused: %v", err)
	}
	if len(result.Gaps.Gaps) != 1 || !near(result.Gaps.Gaps[0].DiscAt, 150) {
		t.Fatalf("gaps %+v; want one at 150 s, 30 s into the second clip", result.Gaps.Gaps)
	}
}

func TestRunOfSeveralCleanClipsStops(t *testing.T) {
	runner := &discRunner{t: t, units: 12, units2: 6}
	if _, err := Run(context.Background(), twoClipPlan(t), runner, nil); !errors.Is(err, ErrNoDamage) {
		t.Fatalf("err %v; want no damage", err)
	}
}

func TestRunFallsBackToTheBiggestStreamWhenThePlaylistCannotBeUsed(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	plan.Playlist = "00999.mpls" // not on the disc
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 1 || len(result.Warnings) == 0 {
		t.Fatalf("streams %d, warnings %v; want the biggest stream and a warning",
			len(result.Streams), result.Warnings)
	}
}

// probeDuration is a media file's length in seconds.
func probeDuration(t *testing.T, path string) float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatal(err)
	}
	return seconds
}

func TestRunOfAPlaylistOfOneClipRipsTheDiscsTitleAsBefore(t *testing.T) {
	requireFFmpeg(t)
	runner := &discRunner{t: t, units: 12, zero: []int{3, 4, 9}}
	plan := newPlan(t)
	plan.Playlist = "00800.mpls"
	result, err := Run(context.Background(), plan, runner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Streams) != 1 || len(result.Warnings) != 0 {
		t.Fatalf("streams %d, warnings %v; want the one clip, no warning",
			len(result.Streams), result.Warnings)
	}
	if !slices.Equal(runner.titles, []string{"4", "4", "4"}) {
		t.Fatalf("titles %v; want the disc's title 4 for each rip", runner.titles)
	}
}
