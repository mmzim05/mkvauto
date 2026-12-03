package profile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/tools"
)

// A grav1synth diff table (Flyboys) with the luma strength changed so the
// three entries with grain differ, plus one without grain.
// flyboysChroma are the chroma and AR lines of every sample entry.
const flyboysChroma = `
sCb 6 0 27 54 27 81 27 121 31 174 30 255 30
sCr 4 0 30 94 30 161 30 255 29
cY 8 -5 -2 -2 -1 -6 2 -11 -1 2 11 9 7 -10 -6 1 -6 74 21 17 6 5 4 91
cCb 7 -2 6 -10 2 -1 6 -7 10 -24 29 -17 5 -9 2 -30 -6 91 45 1 8 -1 28 104 -6
cCr 5 -1 3 -7 1 -4 4 -5 9 -22 25 -17 7 -6 -2 -30 -5 95 45 -1 8 2 27 103 14`

const sampleTable = `filmgrn1
E 0 417083 1 10956 1
	p 3 8 0 11 0 1 128 192 256 128 192 256
	sY 2  0 60 255 60
	sCb 6 0 27 54 27 81 27 121 31 174 30 255 30
	sCr 4 0 30 94 30 161 30 255 29
	cY 8 -5 -2 -2 -1 -6 2 -11 -1 2 11 9 7 -10 -6 1 -6 74 21 17 6 5 4 91
	cCb 7 -2 6 -10 2 -1 6 -7 10 -24 29 -17 5 -9 2 -30 -6 91 45 1 8 -1 28 104 -6
	cCr 5 -1 3 -7 1 -4 4 -5 9 -22 25 -17 7 -6 -2 -30 -5 95 45 -1 8 2 27 103 14
E 417083 834166 1 111 1
	p 3 8 0 11 0 1 128 192 256 128 192 256
	sY 2  0 20 255 20
	sCb 6 0 27 54 27 81 27 121 31 174 30 255 30
	sCr 4 0 30 94 30 161 30 255 29
	cY 8 -5 -2 -2 -1 -6 2 -11 -1 2 11 9 7 -10 -6 1 -6 74 21 17 6 5 4 91
	cCb 7 -2 6 -10 2 -1 6 -7 10 -24 29 -17 5 -9 2 -30 -6 91 45 1 8 -1 28 104 -6
	cCr 5 -1 3 -7 1 -4 4 -5 9 -22 25 -17 7 -6 -2 -30 -5 95 45 -1 8 2 27 103 14
E 834166 1251250 1 222 1
	p 3 8 0 11 0 1 128 192 256 128 192 256
	sY 2  0 40 255 40
	sCb 6 0 27 54 27 81 27 121 31 174 30 255 30
	sCr 4 0 30 94 30 161 30 255 29
	cY 8 -5 -2 -2 -1 -6 2 -11 -1 2 11 9 7 -10 -6 1 -6 74 21 17 6 5 4 91
	cCb 7 -2 6 -10 2 -1 6 -7 10 -24 29 -17 5 -9 2 -30 -6 91 45 1 8 -1 28 104 -6
	cCr 5 -1 3 -7 1 -4 4 -5 9 -22 25 -17 7 -6 -2 -30 -5 95 45 -1 8 2 27 103 14
E 1251250 1668333 0 333 1
	p 3 8 0 11 0 1 128 192 256 128 192 256
	sY 0
	sCb 6 0 27 54 27 81 27 121 31 174 30 255 30
	sCr 4 0 30 94 30 161 30 255 29
	cY 8 -5 -2 -2 -1 -6 2 -11 -1 2 11 9 7 -10 -6 1 -6 74 21 17 6 5 4 91
	cCb 7 -2 6 -10 2 -1 6 -7 10 -24 29 -17 5 -9 2 -30 -6 91 45 1 8 -1 28 104 -6
	cCr 5 -1 3 -7 1 -4 4 -5 9 -22 25 -17 7 -6 -2 -30 -5 95 45 -1 8 2 27 103 14
`

func TestFilmGrainTableTakesTheMedianEntryForTheWholeFilm(t *testing.T) {
	entries, err := parseGrainTable(sampleTable)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[0].strength != 60 || entries[3].strength != 0 {
		t.Fatalf("entries = %+v", entries)
	}
	table, err := filmGrainTable(entries)
	if err != nil {
		t.Fatal(err)
	}
	want := "filmgrn1\nE 0 " + grainTableEnd + " 1 222 1\n" +
		"\tp 3 8 0 11 0 1 128 192 256 128 192 256\n\tsY 2  0 40 255 40\n" +
		strings.ReplaceAll(flyboysChroma, "\n", "\n\t")[1:] + "\n"
	if table != want {
		t.Errorf("table =\n%s\nwant\n%s", table, want)
	}
	if again, err := parseGrainTable(table); err != nil || len(again) != 1 {
		t.Errorf("the film table does not read back: %v, %v", again, err)
	}
}

func TestParseGrainTableRejectsBadInput(t *testing.T) {
	for name, text := range map[string]string{
		"no header":     "E 0 1 1 1 1\n\tsY 0\n",
		"no entries":    "filmgrn1\n",
		"short entry":   "filmgrn1\nE 0 1\n",
		"bad scaling":   "filmgrn1\nE 0 1 1 1 1\n\tsY 2 0 10\n",
		"orphan params": "filmgrn1\n\tsY 0\n",
	} {
		if _, err := parseGrainTable(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := filmGrainTable([]grainEntry{{seed: "1"}}); err == nil ||
		!strings.Contains(err.Error(), "no grain") {
		t.Errorf("grainless table accepted: %v", err)
	}
}

func TestApplyGrainTableWritesTheTableIntoTheEncode(t *testing.T) {
	grav1synth, err := tools.Grav1synth()
	if err != nil {
		t.Skip("no grav1synth:", err)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	path := filepath.Join(t.TempDir(), "encode.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i",
		"testsrc2=s=320x240:d=1:r=24", "-c:v", "libsvtav1", "-preset", "12",
		path).CombinedOutput()
	if err != nil {
		t.Skipf("no AV1 encoder: %v: %s", err, out)
	}
	entries, err := parseGrainTable(sampleTable)
	if err != nil {
		t.Fatal(err)
	}
	table, err := filmGrainTable(entries)
	if err != nil {
		t.Fatal(err)
	}
	settings := Settings{GrainTable: table}
	if err := settings.ApplyGrainTable(context.Background(), path, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	inspected := filepath.Join(t.TempDir(), "inspected.tbl")
	out, err = exec.Command(grav1synth, "inspect", path, "-o", inspected,
		"-y").CombinedOutput()
	if err != nil {
		t.Fatalf("grav1synth inspect: %v: %s", err, out)
	}
	got, err := os.ReadFile(inspected)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "sY 2  0 40 255 40") &&
		!strings.Contains(string(got), "sY 2 0 40 255 40") {
		t.Errorf("the encode does not carry the table's grain:\n%s", got)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*grain*"))
	if err != nil || len(matches) > 0 {
		t.Errorf("left temporary files: %v", matches)
	}
}

func TestDenoiseLevels(t *testing.T) {
	cases := []struct {
		estimate int
		want     []int
	}{
		{17, []int{17, 8, 4}},
		{8, []int{8, 4}},
		{6, []int{6, 4}},
		{4, []int{4}},
		{0, []int{4}},
	}
	for _, c := range cases {
		if got := denoiseLevels(c.estimate); !slices.Equal(got, c.want) {
			t.Errorf("denoiseLevels(%d) = %v, want %v", c.estimate, got, c.want)
		}
	}
}

// A blurred encode has more structure error than the source against
// itself.
func TestStructureError(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mkv")
	blurred := filepath.Join(dir, "blurred.mkv")
	for path, filter := range map[string]string{source: "null", blurred: "gblur=sigma=2"} {
		out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi",
			"-i", "testsrc2=size=320x240:rate=10:duration=1", "-vf", filter,
			"-c:v", "ffv1", path).CombinedOutput()
		if err != nil {
			t.Fatalf("make clip: %v: %s", err, out)
		}
	}
	same, err := structureError(context.Background(), source, source)
	if err != nil {
		t.Fatal(err)
	}
	soft, err := structureError(context.Background(), blurred, source)
	if err != nil {
		t.Fatal(err)
	}
	if same > 0.001 || soft <= same+0.01 {
		t.Fatalf("structure error: same %.4f, blurred %.4f", same, soft)
	}
}

func TestScaleGrainTable(t *testing.T) {
	table := "filmgrn1\nE 0 9 1 7 1\n\tp 3 8 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 96 255 200\n\tsCb 1 0 25\n\tsCr 0\n"
	got := scaleGrainTable(table, 1.5)
	want := "filmgrn1\nE 0 9 1 7 1\n\tp 3 8 0 11 0 1 128 192 256 128 192 256\n" +
		"\tsY 2 0 144 255 255\n\tsCb 1 0 38\n\tsCr 0\n"
	if got != want {
		t.Errorf("scaled table =\n%s\nwant\n%s", got, want)
	}
}
