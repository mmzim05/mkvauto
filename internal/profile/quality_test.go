package profile

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQualityDataSurvivesASaveAndALoad(t *testing.T) {
	dir := t.TempDir()
	want := &Quality{Duration: 5000,
		Raw:     MediaSize{Bytes: 10, Streams: []StreamSize{{Index: 0, Type: "video", Codec: "h264", Bytes: 8}}, Bitrate: []float64{1, 2}},
		Encoded: MediaSize{Bytes: 5},
		Sections: []Section{{At: 100, Seconds: 6, Kind: "busy", VMAF: 96.5, VMAFMin: 90,
			PSNR: 42, SSIM: 0.99, Detail: 0.91, HasDetail: true, HasGrain: true,
			RawFine: 3, EncodedFine: 3.2, Thumb: "section-100.jpg"}}}
	if err := SaveQuality(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadQuality(dir)
	if err != nil || got == nil {
		t.Fatalf("LoadQuality = %v, %v", got, err)
	}
	if got.Version != 1 || got.Duration != 5000 || len(got.Sections) != 1 ||
		got.Sections[0] != want.Sections[0] || got.Raw.Streams[0].Bytes != 8 ||
		got.Raw.Bitrate[1] != 2 {
		t.Fatalf("loaded %+v; want what was saved", got)
	}
}

func TestAMovieWithoutQualityDataOrWithANewerFileHasNone(t *testing.T) {
	dir := t.TempDir()
	if q, err := LoadQuality(dir); q != nil || err != nil {
		t.Fatalf("an old movie gave %v, %v; want nothing and no error", q, err)
	}
	os.WriteFile(filepath.Join(dir, QualityFile), []byte(`{"version": 99}`), 0o644)
	if q, err := LoadQuality(dir); q != nil || err != nil {
		t.Fatalf("a newer file gave %v, %v; want it ignored", q, err)
	}
	os.WriteFile(filepath.Join(dir, QualityFile), []byte(`{broken`), 0o644)
	if _, err := LoadQuality(dir); err == nil {
		t.Fatal("a broken file was not reported")
	}
}

func TestTheSectionsAreTheSelectorsPlacesThenTheLastChecksThenEvenlySpread(t *testing.T) {
	settings := &Settings{Spots: []Spot{{At: 900, Kind: "grain"}, {At: 100, Kind: "busy"},
		{At: 102, Kind: "grain"}, {At: 4999, Kind: "grain"}}}
	got := sectionSpots(settings, nil, 5000)
	// In film order; 102 is inside the section that starts at 100; 4999
	// leaves no room for a whole section.
	if len(got) != 2 || got[0].At != 100 || got[0].Kind != "busy" || got[1].At != 900 {
		t.Fatalf("spots from the settings = %+v", got)
	}
	previous := &Quality{Sections: []Section{{At: 300, Kind: "grain"}}}
	if got := sectionSpots(&Settings{}, previous, 5000); len(got) != 1 || got[0].At != 300 {
		t.Fatalf("spots of the last check = %+v", got)
	}
	got = sectionSpots(nil, nil, 5000)
	if len(got) != reportSpots || got[0].Kind != "spread" || got[0].At < 250 {
		t.Fatalf("spread spots = %+v", got)
	}
}

func TestManyPlacesAreThinnedAcrossTheWholeFilm(t *testing.T) {
	var spots []Spot
	for i := 0; i < 40; i++ {
		spots = append(spots, Spot{At: float64(i * 100), Kind: "grain"})
	}
	got := thinSpots(spots, 4100)
	if len(got) != maxSections || got[0].At != 0 || got[len(got)-1].At < 3500 {
		t.Fatalf("thinned to %d places, first %v last %v", len(got), got[0].At, got[len(got)-1].At)
	}
}

func TestPacketsBecomeStreamBytesAndABitratePerBucket(t *testing.T) {
	packets := parsePackets("0,0.000000,1000\n0,10.5,2000\n1,5.0,500\n0,31.0,4000\nbroken\n0,N/A,100\n")
	if len(packets) != 5 {
		t.Fatalf("parsed %d packets, want 5 (the broken line is skipped)", len(packets))
	}
	rates := bucketBitrate(packets, 0, 30)
	// Bucket 0: 1000+2000+100 bytes over 30 s; bucket 1: 4000 bytes over
	// the film's last second.
	if len(rates) != 2 || rates[0] < 0.82 || rates[0] > 0.84 {
		t.Fatalf("rates = %v", rates)
	}
	if got := bucketBitrate(packets, 7, 30); len(got) != 0 {
		t.Fatalf("a stream with no packets gave %v", got)
	}
}

func TestPooledScoresOfALibvmafLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "v.json")
	os.WriteFile(log, []byte(`{"pooled_metrics":{"vmaf":{"mean":96.5,"min":91.2},
		"psnr_y":{"mean":43.1,"min":40},"float_ssim":{"mean":0.995,"min":0.99}}}`), 0o644)
	got, err := readScores(log)
	if err != nil || got.vmaf != 96.5 || got.vmafMin != 91.2 || got.psnr != 43.1 || got.ssim != 0.995 {
		t.Fatalf("scores = %+v, %v", got, err)
	}
	os.WriteFile(log, []byte(`{"pooled_metrics":{}}`), 0o644)
	if _, err := readScores(log); err == nil {
		t.Fatal("a log with no VMAF was accepted")
	}
}

func TestTheReportLinesAndSummaryCarryThePictureScores(t *testing.T) {
	q := &Quality{Sections: []Section{
		{At: 130, Kind: "busy", VMAF: 97, VMAFMin: 94, PSNR: 44, HasGrain: true,
			RawFine: 4, EncodedFine: 4.4, RawCoarse: 6, EncodedCoarse: 6, Detail: 0.95, HasDetail: true},
		{At: 3000, Kind: "grain", VMAF: 93, VMAFMin: 80, PSNR: 40}}}
	if line := q.Sections[0].line(); !strings.Contains(line, "0:02:10") ||
		!strings.Contains(line, "busy") || !strings.Contains(line, "+10%") ||
		!strings.Contains(line, "0.9500") {
		t.Errorf("line = %q", line)
	}
	if line := q.Sections[1].line(); !strings.Contains(line, "no dark plain area") {
		t.Errorf("line without grain = %q", line)
	}
	summary := q.summary()
	for _, want := range []string{"VMAF 95.0 on average, 93.0 at the worst section, 80.0 at the worst frame",
		"detail: 0.9500"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q lacks %q", summary, want)
		}
	}
}

// fakeFFmpeg puts stand-ins for ffmpeg and ffprobe first on the PATH. The
// ffmpeg writes a libvmaf log when asked for one and a file for the last
// argument otherwise; the ffprobe answers the three questions the check asks.
func fakeFFmpeg(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	ffmpeg := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    *log_path=*) log="${arg##*log_path=}" ;;
  esac
  last="$arg"
done
if [ -n "$log" ]; then
  echo '{"pooled_metrics":{"vmaf":{"mean":95,"min":88},"psnr_y":{"mean":42},"float_ssim":{"mean":0.99}}}' > "$log"
else
  echo picture > "$last"
fi
`
	ffprobe := `#!/bin/sh
case "$*" in
  *packet=*) printf '0,0.0,1000\n0,31.0,2000\n1,1.0,300\n' ;;
  *codec_type*) echo '{"streams":[{"index":0,"codec_type":"video","codec_name":"av1"},{"index":1,"codec_type":"audio","codec_name":"ac3","tags":{"language":"eng"}}]}' ;;
  *) echo '{"streams":[{"width":1920,"height":1080,"pix_fmt":"yuv420p","avg_frame_rate":"24/1","codec_name":"h264"}],"format":{"duration":"600"}}' ;;
esac
`
	for name, body := range map[string]string{"ffmpeg": ffmpeg, "ffprobe": ffprobe} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Fatal(err)
	}
}

func TestFrameScoresAndThumbsComeFromFFmpegRuns(t *testing.T) {
	fakeFFmpeg(t)
	got, err := frameScores(t.Context(), "raw.mkv", "enc.mkv", Crop{}, 100, 6)
	if err != nil || got.vmaf != 95 || got.vmafMin != 88 || got.psnr != 42 || got.ssim != 0.99 {
		t.Fatalf("frameScores = %+v, %v", got, err)
	}
	dir := t.TempDir()
	quality := &Quality{Sections: []Section{{At: 10, Seconds: 6, VMAF: 99}, {At: 200, Seconds: 6, VMAF: 70},
		{At: 300, Seconds: 6, VMAF: 80}, {At: 400, Seconds: 6, VMAF: 90}, {At: 500, Seconds: 6, VMAF: 91},
		{At: 600, Seconds: 6, VMAF: 92}}}
	if err := saveThumbs(t.Context(), "raw.mkv", "enc.mkv", dir, Crop{}, quality); err != nil {
		t.Fatal(err)
	}
	var with []float64
	for _, s := range quality.Sections {
		if s.Thumb != "" {
			with = append(with, s.At)
			if _, err := os.Stat(filepath.Join(dir, QualityThumbs, s.Thumb)); err != nil {
				t.Errorf("no picture for %v: %v", s.At, err)
			}
		}
	}
	if len(with) != worstThumbs || quality.Sections[0].Thumb != "" {
		t.Fatalf("pictures for %v; want the %d lowest VMAF and not the best (10)", with, worstThumbs)
	}
}

func TestMeasuringTheSectionsGivesPictureScoresSizesAndBitrate(t *testing.T) {
	fakeFFmpeg(t)
	dir := t.TempDir()
	raw := filepath.Join(dir, "raw.mkv")
	enc := filepath.Join(dir, "enc.mkv")
	os.WriteFile(raw, make([]byte, 4000), 0o644)
	os.WriteFile(enc, make([]byte, 1000), 0o644)
	settings := &Settings{Spots: []Spot{{At: 100, Kind: "busy"}, {At: 300, Kind: "grain"}}}
	var last float64
	quality, err := MeasureQuality(t.Context(), raw, enc, dir, settings, func(done float64) {
		if done < last {
			t.Errorf("progress went back from %v to %v", last, done)
		}
		last = done
	})
	if err != nil {
		t.Fatal(err)
	}
	if last != 1 || len(quality.Sections) != 2 || quality.Sections[0].Kind != "busy" ||
		quality.Sections[0].VMAF != 95 || quality.Duration != 600 {
		t.Fatalf("quality = %+v, progress %v", quality, last)
	}
	if quality.Raw.Bytes != 4000 || quality.Encoded.Bytes != 1000 {
		t.Fatalf("sizes = %d / %d", quality.Raw.Bytes, quality.Encoded.Bytes)
	}
	streams := quality.Encoded.Streams
	if len(streams) != 2 || streams[0].Bytes != 3000 || streams[1].Bytes != 300 ||
		streams[1].Language != "eng" || len(quality.Encoded.Bitrate) != 2 {
		t.Fatalf("encoded streams = %+v bitrate %v", streams, quality.Encoded.Bitrate)
	}
}
