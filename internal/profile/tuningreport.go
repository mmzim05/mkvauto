package profile

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
)

// The tuning report (#128): one PDF per film, written after the grain
// pass and right before the full encode: the denoise graphs, the encoder
// graphs with fit lines and knees, points coloured per preset, the time
// estimates, then the preset that will be used.

// DenoisePoint is one measured variant of a denoiser: the share of noise
// removed and the share of detail kept (both 0..1).
type DenoisePoint struct{ Removed, Kept float64 }

// DenoiseSeries is a denoiser's points for one group, and what was chosen.
type DenoiseSeries struct {
	Denoiser string
	Points   []DenoisePoint
	Chosen   *DenoisePoint
}

// TuningReport is everything the PDF shows.
type TuningReport struct {
	Title   string
	Date    time.Time
	Denoise map[int][]DenoiseSeries // by group
	Sweeps  []GroupSweep
	Seconds map[int]float64 // footage per group, to pick the groups to chart
	Metrics []Metric
	Plans   []PresetPlan
	Chosen  string // the preset the encode will use ("" = not yet)
	Ideal   time.Duration
	Notes   []string
	// MaxGroups is how many groups get charts (the longest ones; default 4).
	MaxGroups int
}

var (
	colInk      = RGB{0.1, 0.1, 0.1}
	colGrey     = RGB{0.6, 0.6, 0.6}
	colQuality  = RGB{0.85, 0.2, 0.2}
	colBalanced = RGB{0.15, 0.6, 0.25}
	colSaver    = RGB{0.15, 0.35, 0.85}
	colWarn     = RGB{0.8, 0.4, 0}
)

func presetColour(name string) RGB {
	switch name {
	case "quality":
		return colQuality
	case "balanced":
		return colBalanced
	}
	return colSaver
}

// chartBox is where a chart sits on a page.
type chartBox struct{ x, y, w, h float64 }

type chartSeries struct {
	pts    [][2]float64
	colour RGB
	line   bool
	size   float64
}

// drawChart draws axes, labels and series in data coordinates.
func drawChart(p *pdfPage, b chartBox, title, xl, yl string, series []chartSeries) {
	lo := [2]float64{math.Inf(1), math.Inf(1)}
	hi := [2]float64{math.Inf(-1), math.Inf(-1)}
	for _, s := range series {
		for _, pt := range s.pts {
			for i := 0; i < 2; i++ {
				lo[i], hi[i] = math.Min(lo[i], pt[i]), math.Max(hi[i], pt[i])
			}
		}
	}
	p.Text(b.x, b.y+b.h+8, 9, true, colInk, title)
	if math.IsInf(lo[0], 1) {
		p.Text(b.x+4, b.y+b.h/2, 8, false, colGrey, "no data")
		return
	}
	for i := 0; i < 2; i++ {
		if hi[i]-lo[i] < 1e-12 {
			lo[i] -= 0.5
			hi[i] += 0.5
		}
		pad := (hi[i] - lo[i]) * 0.05
		lo[i] -= pad
		hi[i] += pad
	}
	px := func(x float64) float64 { return b.x + (x-lo[0])/(hi[0]-lo[0])*b.w }
	py := func(y float64) float64 { return b.y + (y-lo[1])/(hi[1]-lo[1])*b.h }
	p.Line(b.x, b.y, b.x+b.w, b.y, 0.6, colInk)
	p.Line(b.x, b.y, b.x, b.y+b.h, 0.6, colInk)
	p.Text(b.x, b.y-9, 6.5, false, colGrey, fmt.Sprintf("%.3g", lo[0]))
	p.Text(b.x+b.w-24, b.y-9, 6.5, false, colGrey, fmt.Sprintf("%.3g", hi[0]))
	p.Text(b.x+b.w/2-20, b.y-9, 6.5, false, colInk, xl)
	p.Text(b.x-2, b.y+b.h+1, 6.5, false, colGrey, fmt.Sprintf("%.3g %s", hi[1], yl))
	p.Text(b.x-2, b.y-18, 6.5, false, colGrey, fmt.Sprintf("low %.3g", lo[1]))
	for _, s := range series {
		if s.line {
			var xy []float64
			for _, pt := range s.pts {
				xy = append(xy, px(pt[0]), py(pt[1]))
			}
			p.Polyline(xy, 1, s.colour)
			continue
		}
		size := s.size
		if size == 0 {
			size = 3
		}
		for _, pt := range s.pts {
			p.Square(px(pt[0]), py(pt[1]), size, s.colour)
		}
	}
}

// Render builds the report's PDF.
func (r TuningReport) Render() []byte {
	var d pdfDoc
	r.summaryPage(d.Page())
	r.denoisePages(&d)
	r.encoderPages(&d)
	return d.Bytes()
}

func (r TuningReport) summaryPage(p *pdfPage) {
	y := 800.0
	line := func(size float64, bold bool, c RGB, s string) {
		p.Text(50, y, size, bold, c, s)
		y -= size + 6
	}
	line(18, true, colInk, "Encoder tuning report")
	line(12, false, colInk, r.Title)
	line(9, false, colGrey, r.Date.Format("2006-01-02 15:04"))
	y -= 10
	line(11, true, colInk, "Presets (estimated for the whole film)")
	for _, pl := range r.Plans {
		c := colInk
		text := fmt.Sprintf("%-9s  size %s   encoder time %s", pl.Name, bytesText(pl.EstBytes), timeText(pl.EstTime))
		line(9, pl.Name == r.Chosen, presetColour(pl.Name), text)
		if pl.Warning != "" {
			c = colWarn
			line(8, false, c, "   WARNING: "+pl.Warning)
		}
		if pl.Clamped > 0 {
			line(8, false, colGrey, fmt.Sprintf("   %d scenes lowered to keep neighbours within the CRF step", pl.Clamped))
		}
	}
	if r.Chosen != "" {
		line(10, true, colInk, "Chosen: "+r.Chosen)
	}
	if r.Ideal > 0 {
		line(8, false, colGrey, "Ideal film time: "+hoursMinutes(r.Ideal)+" (an ideal, not a limit)")
	}
	y -= 10
	if len(r.Notes) > 0 {
		line(11, true, colInk, "Notes")
		for _, n := range r.Notes {
			if len(n) > 110 {
				n = n[:107] + "..."
			}
			line(8, false, colInk, "- "+n)
			if y < 60 {
				break
			}
		}
	}
}

// topGroups are the groups to chart: the longest by footage.
func (r TuningReport) topGroups(ids []int) []int {
	n := r.MaxGroups
	if n == 0 {
		n = 4
	}
	sort.Slice(ids, func(i, j int) bool {
		if r.Seconds[ids[i]] != r.Seconds[ids[j]] {
			return r.Seconds[ids[i]] > r.Seconds[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > n {
		ids = ids[:n]
	}
	return ids
}

func (r TuningReport) denoisePages(d *pdfDoc) {
	var ids []int
	for g := range r.Denoise {
		ids = append(ids, g)
	}
	ids = r.topGroups(ids)
	if len(ids) == 0 {
		return
	}
	p := d.Page()
	p.Text(50, 800, 14, true, colInk, "Denoise: detail kept against noise removed")
	p.Text(50, 785, 8, false, colGrey, "Each point is a denoise setting; the square is the strength chosen. Further right is more noise removed.")
	cols := []RGB{colQuality, colBalanced, colSaver, colWarn, colGrey}
	for i, g := range ids {
		box := chartBox{x: 70 + float64(i%2)*250, y: 600 - float64(i/2)*270, w: 200, h: 190}
		var series []chartSeries
		for j, s := range r.Denoise[g] {
			cs := chartSeries{colour: cols[j%len(cols)], size: 3}
			for _, pt := range s.Points {
				cs.pts = append(cs.pts, [2]float64{pt.Removed * 100, pt.Kept * 100})
			}
			series = append(series, cs)
			if s.Chosen != nil {
				series = append(series, chartSeries{pts: [][2]float64{{s.Chosen.Removed * 100, s.Chosen.Kept * 100}}, colour: colInk, size: 6})
			}
		}
		drawChart(p, box, fmt.Sprintf("Group %d", g), "noise removed %", "detail kept %", series)
		for j, s := range r.Denoise[g] {
			p.Text(box.x+4+float64(j)*60, box.y-30, 7, false, cols[j%len(cols)], s.Denoiser)
		}
	}
}

func (r TuningReport) encoderPages(d *pdfDoc) {
	var ids []int
	byGroup := map[int]GroupSweep{}
	for _, s := range r.Sweeps {
		ids = append(ids, s.Group)
		byGroup[s.Group] = s
	}
	for _, g := range r.topGroups(ids) {
		p := d.Page()
		p.Text(50, 800, 14, true, colInk, fmt.Sprintf("Encoder, group %d: score against size", g))
		p.Text(50, 785, 8, false, colGrey, "Grey squares are measured; black line is the fit; large black square the knee; coloured squares the presets' CRFs.")
		for i, m := range r.Metrics {
			sw := byGroup[g]
			k, err := fitCurve(sw.Points, m)
			box := chartBox{x: 70 + float64(i%2)*250, y: 600 - float64(i/2)*185, w: 200, h: 120}
			title := fmt.Sprintf("%s (weight %g)", m.Name, m.Weight)
			if err != nil {
				drawChart(p, box, title, "", "", nil)
				continue
			}
			var meas, fit, knee []([2]float64)
			for _, pt := range sw.Points {
				if v, ok := pt.Scores[m.Name]; ok {
					meas = append(meas, [2]float64{math.Log(pt.BytesPerSecond), v})
				}
			}
			for j := 0; j <= 40; j++ {
				x := k.lo + float64(j)/40*(k.hi-k.lo)
				fit = append(fit, [2]float64{x, k.flip * k.g(x)})
			}
			kx := k.knee()
			knee = [][2]float64{{kx, k.flip * k.g(kx)}}
			series := []chartSeries{{pts: meas, colour: colGrey, size: 3.5}, {pts: fit, colour: colInk, line: true},
				{pts: knee, colour: colInk, size: 7}}
			for _, pl := range r.Plans {
				for _, sc := range pl.Scenes {
					if sc.Group == g {
						x := k.xOfCRF(float64(sc.CRF))
						series = append(series, chartSeries{pts: [][2]float64{{x, k.flip * k.g(x)}}, colour: presetColour(pl.Name), size: 5})
						break
					}
				}
			}
			drawChart(p, box, title, "ln bytes/s", "", series)
		}
		for j, pl := range r.Plans {
			p.Text(70+float64(j)*70, 770, 8, true, presetColour(pl.Name), pl.Name)
		}
	}
}

func bytesText(b float64) string {
	switch {
	case b >= 1e9:
		return fmt.Sprintf("%.1f GB", b/1e9)
	case b >= 1e6:
		return fmt.Sprintf("%.0f MB", b/1e6)
	}
	return fmt.Sprintf("%.0f kB", b/1e3)
}

// WriteReport writes the report as "Tuning report.pdf" in dir (the title's
// reports folder). An earlier one is kept under its own date, never
// overwritten.
func WriteReport(dir string, r TuningReport) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "Tuning report.pdf")
	if st, err := os.Stat(path); err == nil {
		old := filepath.Join(dir, "Tuning report ("+st.ModTime().Format("2006-01-02 1504")+").pdf")
		for i := 2; ; i++ {
			if _, err := os.Stat(old); err != nil {
				break
			}
			old = filepath.Join(dir, fmt.Sprintf("Tuning report (%s %d).pdf", st.ModTime().Format("2006-01-02 1504"), i))
		}
		if err := os.Rename(path, old); err != nil {
			return "", err
		}
	}
	if err := fsutil.WriteFileAtomic(path, r.Render(), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// timeText is a duration for people: seconds under a minute, minutes under
// an hour, else hours and minutes.
func timeText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%.0f s", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.0f min", d.Minutes())
	}
	return hoursMinutes(d)
}
