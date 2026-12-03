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

// reportSpots is how many places of the film the report compares.
const reportSpots = 12

// Report compares a finished encode with its raw rip at reportSpots
// places of the film, evenly spread: the grain (fine and coarse, in the
// dark plain areas where it is measured) and the detail (SSIM with the
// grain smoothed away, as structureError). It returns the report text,
// headed by the encoder settings and why they were chosen. step is told
// how much is done (0 to 1).
func Report(ctx context.Context, raw, encoded string, settings *Settings,
	step func(done float64)) (string, error) {
	source, err := probe(ctx, raw)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "mkvauto encode report, %s\n\n", time.Now().Format("2006-01-02 15:04"))
	rawInfo, err := os.Stat(raw)
	if err != nil {
		return "", err
	}
	encodedInfo, err := os.Stat(encoded)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&text, "Size: raw %.1f GB, encode %.1f GB (%.0f%% of the raw)\n",
		gigabytes(rawInfo.Size()), gigabytes(encodedInfo.Size()),
		100*float64(encodedInfo.Size())/float64(rawInfo.Size()))
	if settings != nil {
		fmt.Fprintf(&text, "Settings: %s, CRF %g, preset %s", settings.Class,
			settings.Quality, settings.EncoderPreset)
		if settings.Options != "" {
			fmt.Fprintf(&text, ", %s", settings.Options)
		}
		if settings.GrainTable != "" {
			text.WriteString(", grain table")
		}
		text.WriteString("\n\nWhy:\n")
		for _, reason := range settings.Reasons {
			fmt.Fprintf(&text, "- %s\n", reason)
		}
	}

	text.WriteString("\nEncode against the raw at " + strconv.Itoa(reportSpots) +
		" places (grain: dark plain areas; detail: SSIM with the grain smoothed away, 1 = identical):\n")
	text.WriteString("  time      grain fine raw/encode   coarse raw/encode   detail\n")
	var fineRatios, coarseRatios, details []float64
	for index := range reportSpots {
		step(float64(index) / reportSpots)
		at := source.Duration * (0.05 + 0.85*(float64(index)+0.5)/reportSpots)
		line := fmt.Sprintf("  %-9s", clock(at))
		rawGrain, _, rawErr := measureGrain(ctx, raw, at, sampleSeconds, 2)
		encodedGrain, _, encodedErr := measureGrain(ctx, encoded, at, sampleSeconds, 2)
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case rawErr != nil || encodedErr != nil:
			line += " grain not measured            "
		case rawGrain.Blocks == 0 || rawGrain.Fine == 0:
			line += " no dark plain area             "
		default:
			fineRatio := encodedGrain.Fine / rawGrain.Fine
			fineRatios = append(fineRatios, fineRatio)
			line += fmt.Sprintf(" %5.2f/%5.2f %+5.0f%%", rawGrain.Fine,
				encodedGrain.Fine, 100*(fineRatio-1))
			if rawGrain.Coarse > 0 {
				coarseRatio := encodedGrain.Coarse / rawGrain.Coarse
				coarseRatios = append(coarseRatios, coarseRatio)
				line += fmt.Sprintf("   %5.2f/%5.2f %+5.0f%%", rawGrain.Coarse,
					encodedGrain.Coarse, 100*(coarseRatio-1))
			} else {
				line += "                      "
			}
		}
		if detail, err := detailAt(ctx, raw, encoded, at); err == nil {
			details = append(details, detail)
			line += fmt.Sprintf("   %.4f", detail)
		} else if ctx.Err() != nil {
			return "", ctx.Err()
		}
		text.WriteString(line + "\n")
	}
	step(1)
	text.WriteString("\nSummary:\n")
	if len(fineRatios) > 0 {
		fmt.Fprintf(&text, "- grain: %s fine, %s coarse on average (%+.0f%% to %+.0f%% fine)\n",
			signedPercent(mean(fineRatios)-1), signedPercent(mean(coarseRatios)-1),
			100*(slicesMin(fineRatios)-1), 100*(slicesMax(fineRatios)-1))
	}
	if len(details) > 0 {
		fmt.Fprintf(&text, "- detail: %.4f on average, %.4f at worst\n",
			mean(details), slicesMin(details))
	}
	return text.String(), nil
}

// detailAt is the SSIM of the encode against the raw over 4 s at at,
// measured as structureError does: the encode without its synthesized
// grain, both smoothed so grain does not count.
func detailAt(ctx context.Context, raw, encoded string, at float64) (float64, error) {
	start := strconv.FormatFloat(at, 'f', 2, 64)
	loss, err := structureError(ctx, encoded, raw, "-ss", start, "-t", "4")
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
