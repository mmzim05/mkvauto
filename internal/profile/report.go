package profile

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// ReportFile is the encode report in a movie's folder (see Report).
const ReportFile = ".mkvauto-report.txt"

// reportSpots is how many evenly spread places a check measures for a
// movie whose settings kept none (an older queue item).
const reportSpots = 12

// Report compares a finished encode with its raw rip on the short sections
// the settings selector worked on (see MeasureQuality): the picture scores,
// the grain (fine and coarse, in the dark plain areas where it is
// measured) and the detail (SSIM with the grain smoothed away, as
// structureError). It returns the report text, headed by the encoder
// settings and why they were chosen, and the measurements for the charts
// (dir is the movie's folder). step is told how much is done (0 to 1).
func Report(ctx context.Context, raw, encoded, dir string, settings *Settings,
	step func(done float64)) (string, *Quality, error) {
	quality, err := MeasureQuality(ctx, raw, encoded, dir, settings, step)
	if err != nil {
		return "", nil, err
	}
	var text strings.Builder
	if err := writeReportHead(&text, raw, encoded, settings); err != nil {
		return "", nil, err
	}
	text.WriteString("\nEncode against the raw on " + strconv.Itoa(len(quality.Sections)) +
		" sections (the places the selector worked on; VMAF and PSNR per frame; grain: dark plain areas;\n" +
		"detail: SSIM with the grain smoothed away, 1 = identical):\n")
	text.WriteString("  time      kind    vmaf  worst  psnr   grain fine raw/encode   coarse raw/encode   detail\n")
	for _, section := range quality.Sections {
		text.WriteString(section.line() + "\n")
	}
	text.WriteString("\nSummary:\n" + quality.summary())
	return text.String(), quality, nil
}

// line is the section's line of the report.
func (s Section) line() string {
	line := fmt.Sprintf("  %-9s %-7s %5.1f %5.1f %5.1f ", clock(s.At), s.Kind,
		s.VMAF, s.VMAFMin, s.PSNR)
	if !s.HasGrain {
		line += "  no dark plain area                                   "
	} else {
		line += fmt.Sprintf(" %5.2f/%5.2f %+5.0f%%", s.RawFine, s.EncodedFine,
			100*(s.EncodedFine/s.RawFine-1))
		if s.RawCoarse > 0 {
			line += fmt.Sprintf("   %5.2f/%5.2f %+5.0f%%", s.RawCoarse,
				s.EncodedCoarse, 100*(s.EncodedCoarse/s.RawCoarse-1))
		} else {
			line += "                      "
		}
	}
	if s.HasDetail {
		line += fmt.Sprintf("   %.4f", s.Detail)
	}
	return line
}

// summary is the report's closing lines: picture scores, grain and detail
// on average.
func (q *Quality) summary() string {
	var vmaf, worst, fine, coarse, details, xpsnr []float64
	for _, s := range q.Sections {
		vmaf = append(vmaf, s.VMAF)
		worst = append(worst, s.VMAFMin)
		if s.XPSNR > 0 {
			xpsnr = append(xpsnr, s.XPSNR)
		}
		if s.HasGrain {
			fine = append(fine, s.EncodedFine/s.RawFine)
			if s.RawCoarse > 0 {
				coarse = append(coarse, s.EncodedCoarse/s.RawCoarse)
			}
		}
		if s.HasDetail {
			details = append(details, s.Detail)
		}
	}
	var text strings.Builder
	if len(vmaf) > 0 {
		fmt.Fprintf(&text, "- picture: VMAF %.1f on average, %.1f at the worst section, %.1f at the worst frame\n",
			mean(vmaf), slicesMin(vmaf), slicesMin(worst))
	}
	if len(xpsnr) > 0 {
		fmt.Fprintf(&text, "- XPSNR: %.1f dB on average, %.1f dB at the worst section\n",
			mean(xpsnr), slicesMin(xpsnr))
	}
	if len(fine) > 0 {
		fmt.Fprintf(&text, "- grain: %s fine, %s coarse on average (%+.0f%% to %+.0f%% fine)\n",
			signedPercent(mean(fine)-1), signedPercent(mean(coarse)-1),
			100*(slicesMin(fine)-1), 100*(slicesMax(fine)-1))
	}
	if len(details) > 0 {
		fmt.Fprintf(&text, "- detail: %.4f on average, %.4f at worst\n",
			mean(details), slicesMin(details))
	}
	return text.String()
}

// writeReportHead writes the report's title, the sizes and the settings
// with the reasons for them.
func writeReportHead(text *strings.Builder, raw, encoded string,
	settings *Settings) error {
	fmt.Fprintf(text, "mkvauto encode report, %s\n\n", time.Now().Format("2006-01-02 15:04"))
	rawInfo, err := os.Stat(raw)
	if err != nil {
		return err
	}
	encodedInfo, err := os.Stat(encoded)
	if err != nil {
		return err
	}
	fmt.Fprintf(text, "Size: raw %.1f GB, encode %.1f GB (%.0f%% of the raw)\n",
		gigabytes(rawInfo.Size()), gigabytes(encodedInfo.Size()),
		100*float64(encodedInfo.Size())/float64(rawInfo.Size()))
	if settings == nil {
		return nil
	}
	if settings.PredictedBytes > 0 {
		fmt.Fprintf(text, "Predicted size: %.1f GB, the encode is %+.1f%% of it (the clips alone said %.1f GB)\n",
			gigabytes(settings.PredictedBytes),
			100*(float64(encodedInfo.Size())/float64(settings.PredictedBytes)-1),
			gigabytes(settings.SizeEstimate))
	}
	fmt.Fprintf(text, "Settings: %s, CRF %g, preset %s", settings.Class,
		settings.Quality, settings.EncoderPreset)
	if settings.Options != "" {
		fmt.Fprintf(text, ", %s", settings.Options)
	}
	if settings.GrainTable != "" {
		text.WriteString(", grain table")
	}
	text.WriteString("\n\nWhy:\n")
	for _, reason := range settings.Reasons {
		fmt.Fprintf(text, "- %s\n", reason)
	}
	return nil
}

// detailAt is the SSIM of the encode against the raw over 4 s at at,
// measured as structureError does: the encode without its synthesized
// grain, both smoothed so grain does not count.
func detailAt(ctx context.Context, raw, encoded string, crop Crop, at float64) (float64, error) {
	start := strconv.FormatFloat(at, 'f', 2, 64)
	loss, err := structureErrorCropped(ctx, encoded, raw, crop, "-ss", start, "-t", "4")
	return 1 - loss, err
}

func gigabytes(bytes int64) float64 { return float64(bytes) / 1e9 }

func clock(seconds float64) string {
	s := int(seconds)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

func signedPercent(value float64) string {
	if math.IsNaN(value) {
		return "?"
	}
	return fmt.Sprintf("%+.0f%%", 100*value)
}

func slicesMin(values []float64) float64 {
	lowest := math.Inf(1)
	for _, v := range values {
		lowest = math.Min(lowest, v)
	}
	return lowest
}

func slicesMax(values []float64) float64 {
	highest := math.Inf(-1)
	for _, v := range values {
		highest = math.Max(highest, v)
	}
	return highest
}
