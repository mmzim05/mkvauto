package profile

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPDFHasAValidCrossReference(t *testing.T) {
	var d pdfDoc
	p := d.Page()
	p.Text(50, 800, 14, true, RGB{}, "Report (with) parens \\ and ünïcode")
	p.Line(50, 700, 300, 700, 1, RGB{1, 0, 0})
	p.Polyline([]float64{50, 600, 100, 650, 150, 620}, 1.5, RGB{0, 0, 1})
	p.Square(200, 600, 4, RGB{0, 1, 0})
	d.Page().Text(50, 800, 10, false, RGB{}, "second page")
	b := d.Bytes()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("not a pdf")
	}
	s := string(b)
	start, _ := strconv.Atoi(strings.TrimSpace(s[strings.LastIndex(s, "startxref")+9 : strings.LastIndex(s, "%%EOF")]))
	if !strings.HasPrefix(s[start:], "xref") {
		t.Fatalf("startxref %d does not point at xref", start)
	}
	// every xref offset must point at "N 0 obj"
	lines := strings.Split(s[start:], "\n")
	for i := 3; i < len(lines) && strings.HasSuffix(lines[i], " n "); i++ {
		off, _ := strconv.Atoi(lines[i][:10])
		if !strings.HasPrefix(s[off:], fmt.Sprintf("%d 0 obj", i-2)) {
			t.Fatalf("object %d offset %d wrong: %q", i-2, off, s[off:off+12])
		}
	}
	if strings.Count(s, "/Type /Page ") != 2 || !strings.Contains(s, "\\(with\\)") {
		t.Error("two pages and escaped parentheses expected")
	}
}

func TestWriteReportKeepsTheEarlierOneUnderItsDate(t *testing.T) {
	dir := t.TempDir()
	rep := TuningReport{Title: "Test Film", Date: time.Now(), Metrics: DefaultMetrics, Seconds: map[int]float64{1: 40},
		Sweeps: []GroupSweep{syntheticSweep(1, 1)}, Ideal: 6 * time.Hour, Chosen: "balanced",
		Denoise: map[int][]DenoiseSeries{1: {{Denoiser: "nlmeans", Points: []DenoisePoint{{0.1, 0.99}, {0.5, 0.9}, {0.9, 0.7}}, Chosen: &DenoisePoint{0.5, 0.9}}}},
		Notes:   []string{"a note"}}
	scenes := []PassScene{{ID: 1, Group: 1, Start: 0, End: 100}}
	plans, err := PlanPresets(scenes, rep.Sweeps, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rep.Plans = plans
	first, err := WriteReport(dir, rep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteReport(dir, rep); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "Tuning report*.pdf"))
	if len(files) != 2 || filepath.Base(first) != "Tuning report.pdf" {
		t.Fatalf("files %v", files)
	}
	b, _ := os.ReadFile(first)
	if !bytes.HasPrefix(b, []byte("%PDF")) || bytes.Count(b, []byte("/Type /Page ")) < 3 {
		t.Errorf("summary, denoise and encoder pages expected, got %d pages", bytes.Count(b, []byte("/Type /Page ")))
	}
}
