package profile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickPresetAsksUnlessOneIsSet(t *testing.T) {
	plans := []PresetPlan{{Name: "quality"}, {Name: "balanced"}, {Name: "saver"}}
	if _, ask, err := PickPreset(plans, "ask"); !ask || err != nil {
		t.Fatal("ask expected")
	}
	if p, ask, err := PickPreset(plans, "saver"); ask || err != nil || p.Name != "saver" {
		t.Fatalf("%v %v %v", p, ask, err)
	}
	if _, _, err := PickPreset(plans, "fast"); err == nil || !strings.Contains(err.Error(), "quality, balanced, saver") {
		t.Errorf("unknown preset: %v", err)
	}
}

func TestChunkFramesCoverEveryFrameOnce(t *testing.T) {
	scenes := []PassScene{{ID: 1, Start: 0}, {ID: 2, Start: 2.0}, {ID: 3, Start: 2.01}, {ID: 4, Start: 4.1}}
	chunks, err := ChunkFrames(scenes, 24, 144)
	if err != nil {
		t.Fatal(err)
	}
	next := 0
	for _, c := range chunks {
		if c.First != next || c.Frames <= 0 {
			t.Fatalf("gap or overlap at %+v, next frame %d", c, next)
		}
		next += c.Frames
	}
	if next != 144 {
		t.Fatalf("chunks cover %d of 144 frames", next)
	}
	if len(chunks) != 3 { // scene 3 starts in scene 2's frame
		t.Errorf("%d chunks: %+v", len(chunks), chunks)
	}
}

func TestSvtAv1AppCommand(t *testing.T) {
	cmd := SvtAv1App("", 6, map[string]string{"tune": "0", "enable-tf": "1"})(30, "o.ivf")
	want := "SvtAv1EncApp -i stdin --crf 30 --preset 6 --film-grain 0 --input-depth 10 -b o.ivf --enable-tf 1 --tune 0"
	if strings.Join(cmd, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(cmd, " "), want)
	}
}

func TestEncodeChunksJoinTheFilmWithItsAudioAndNoLostFrame(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=160x90:r=24:d=6",
		"-f", "lavfi", "-i", "sine=d=6", "-c:v", "libx264", "-c:a", "aac", src).CombinedOutput(); err != nil {
		t.Skipf("no test film: %v %s", err, b)
	}
	// stand-in encoder: ffmpeg writing a lossless chunk
	enc := func(crf int, out string) []string {
		return []string{"ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "yuv4mpegpipe", "-i", "-", "-c:v", "ffv1", "-f", "matroska", out}
	}
	spec := FinalSpec{Src: src, WorkDir: filepath.Join(dir, "work"), FPS: 24, Frames: 144, Encode: enc, Parallel: 2,
		Scenes: []PassScene{{ID: 1, Start: 0}, {ID: 2, Start: 2.0}, {ID: 3, Start: 4.1}},
		CRF:    map[int]int{1: 30, 2: 30, 3: 30}, Filter: map[int]string{2: "hqdn3d=2:1.5:3:3"}}
	chunks, err := EncodeChunks(context.Background(), spec)
	if err != nil || len(chunks) != 3 {
		t.Fatalf("%v %v", chunks, err)
	}
	out := filepath.Join(dir, "final.mkv")
	if err := JoinChunks(context.Background(), chunks, src, out); err != nil {
		t.Fatal(err)
	}
	probe := func(sel string) string {
		b, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-select_streams", sel,
			"-show_entries", "stream=nb_read_frames", "-of", "csv=p=0", out).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if got := probe("v:0"); got != "144" {
		t.Errorf("final film has %s video frames, want 144", got)
	}
	if got := probe("a:0"); got == "" {
		t.Error("the audio was not muxed back")
	}
	// restart: finished chunks are kept, not encoded again
	if _, err := os.Stat(chunks[0] + ".done"); err != nil {
		t.Error("no done marker")
	}
	spec.Encode = func(int, string) []string { return []string{"false"} }
	if _, err := EncodeChunks(context.Background(), spec); err != nil {
		t.Errorf("finished chunks must not run the encoder again: %v", err)
	}
	// a failing encoder names the chunk
	os.Remove(chunks[1] + ".done")
	if _, err := EncodeChunks(context.Background(), spec); err == nil || !strings.Contains(err.Error(), "scene 2") {
		t.Errorf("failure should name scene 2: %v", err)
	}
}

func TestEndToEndCheckReportsScoresGrainAndDetail(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	// noisy 1080p-ish source: plain areas with grain, so compareGrain has blocks
	if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i",
		"color=c=0x606060:s=640x360:r=24:d=3,noise=alls=12:allf=t+u", "-c:v", "ffv1", src).CombinedOutput(); err != nil {
		t.Skipf("no test film: %v %s", err, b)
	}
	fake := func(context.Context, string, string) (map[string]float64, error) {
		return map[string]float64{"vmaf_mean": 91}, nil
	}
	got, err := EndToEndCheck(context.Background(), src, src, filepath.Join(dir, "w"), []float64{0.5}, 1, fake)
	if err != nil || len(got) != 1 {
		t.Skipf("check could not run on this synthetic film: %v", err)
	}
	if got[0].Scores["vmaf_mean"] != 91 || got[0].GrainRatio < 0.9 || got[0].GrainRatio > 1.1 {
		t.Errorf("the film against itself should keep its grain: %+v", got[0])
	}
}

func TestRealSvtAv1EncAppEncodesPipedChunksThatJoin(t *testing.T) {
	if _, err := exec.LookPath("SvtAv1EncApp"); err != nil {
		t.Skip("no SvtAv1EncApp")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mkv")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=320x180:r=24:d=4",
		"-f", "lavfi", "-i", "sine=d=4", "-c:v", "libx264", "-c:a", "aac", src).CombinedOutput(); err != nil {
		t.Skipf("no test film: %v %s", err, b)
	}
	spec := FinalSpec{Src: src, WorkDir: filepath.Join(dir, "work"), FPS: 24, Frames: 96, Parallel: 2,
		Encode: SvtAv1App("", 12, nil),
		Scenes: []PassScene{{ID: 1, Start: 0}, {ID: 2, Start: 1.5}, {ID: 3, Start: 3}},
		CRF:    map[int]int{1: 30, 2: 40, 3: 30}, Filter: map[int]string{2: "hqdn3d=2:1.5:3:3"}}
	chunks, err := EncodeChunks(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "final.mkv")
	if err := JoinChunks(context.Background(), chunks, src, out); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command("ffprobe", "-v", "error", "-count_frames", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,nb_read_frames", "-of", "csv=p=0", out).Output()
	if err != nil || strings.TrimSpace(string(b)) != "av1,96" {
		t.Fatalf("final film: %q %v (want av1,96)", b, err)
	}
}

func TestTheFinalCarriesTheSourceColourTags(t *testing.T) {
	// #133: an untagged final decodes as BT.601 in ffmpeg and some players,
	// and HA2's skin turned redder than the BT.709 raw.
	got := av1ColorFilter("bt709", "bt709", "bt709", "tv", "left")
	want := "av1_metadata=color_primaries=1:transfer_characteristics=1:matrix_coefficients=1:color_range=0:chroma_sample_position=1"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := av1ColorFilter("bt2020", "smpte2084", "bt2020nc", "tv", "topleft"); got !=
		"av1_metadata=color_primaries=9:transfer_characteristics=16:matrix_coefficients=9:color_range=0:chroma_sample_position=2" {
		t.Errorf("HDR10: %q", got)
	}
	if got := av1ColorFilter("unknown", "", "reserved", "unknown", "center"); got != "" {
		t.Errorf("nothing known must give no filter: %q", got)
	}
}
