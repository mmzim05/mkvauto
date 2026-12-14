package rescue

import (
	"fmt"
	"strings"
)

// Pass is one pass of ddrescue over the disc.
type Pass struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
}

// Sample is how much of the disc was read a time after the recovery began.
type Sample struct {
	Seconds  float64 `json:"seconds"`
	Finished int64   `json:"finished"`
}

// Text is the report a person reads: what the disc gave, and where the
// film is lost.
func (r *Result) Text() string {
	var text strings.Builder
	r.writeDisc(&text)
	r.writeFilm(&text)
	if len(r.Dropped) > 0 {
		text.WriteString("Tracks missing from part of the film:\n")
		for _, track := range r.Dropped {
			fmt.Fprintf(&text, "  %s\n", track)
		}
	}
	if len(r.Warnings) > 0 {
		text.WriteString("Warnings:\n")
		for _, warning := range r.Warnings {
			fmt.Fprintf(&text, "  %s\n", warning)
		}
	}
	return text.String()
}

func (r *Result) writeDisc(text *strings.Builder) {
	disc := r.Disc
	fmt.Fprintf(text, "Disc: %.1f%% read (%s of %s); %d areas unread, %s.",
		disc.Rescued(), gigabytes(disc.Finished), gigabytes(disc.Total),
		len(disc.Unread), gigabytes(disc.Bad+disc.Pending))
	phrases := make([]string, len(r.Passes))
	for i, pass := range r.Passes {
		phrases[i] = "read in " + duration(pass.Seconds)
		if i > 0 {
			phrases[i] = "retried for " + duration(pass.Seconds)
		}
	}
	if len(phrases) > 0 {
		phrases[0] = strings.ToUpper(phrases[0][:1]) + phrases[0][1:]
		text.WriteString(" " + strings.Join(phrases, ", "))
	}
	text.WriteString(".\n")
}

func (r *Result) writeFilm(text *strings.Builder) {
	gaps := r.Gaps
	fmt.Fprintf(text, "Film: %s on the disc; ", minutes(gaps.Length))
	if len(gaps.Gaps) == 0 {
		text.WriteString("nothing lost.\n")
		return
	}
	fmt.Fprintf(text, "%s lost (%.1f%%) in %d gaps, the longest %.1f s.\n",
		minutes(gaps.Lost), gaps.LostPercent(), len(gaps.Gaps), gaps.Longest)
	text.WriteString("Gaps (film time is the disc's clock):\n")
	for i, gap := range gaps.Gaps {
		fmt.Fprintf(text, "  %d. at %s, chapter %d: %.1f s lost, %s unreadable. %s\n",
			i+1, clock(gap.FilmAt), gap.Chapter, gap.Lost, megabytes(gap.Bytes),
			decodeErrors(gap.DecodeErrors))
	}
}

func decodeErrors(count int) string {
	switch count {
	case 0:
		return "No decode errors at the join."
	case 1:
		return "1 decode error at the join."
	}
	return fmt.Sprintf("%d decode errors at the join.", count)
}

// clock is a time as a player shows it: m:ss, or h:mm:ss from an hour.
func clock(seconds float64) string {
	whole := int(seconds)
	if whole >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", whole/3600, whole%3600/60, whole%60)
	}
	return fmt.Sprintf("%d:%02d", whole/60, whole%60)
}

// minutes is a length as "85 min 49 s".
func minutes(seconds float64) string {
	whole := int(seconds + 0.5)
	return fmt.Sprintf("%d min %d s", whole/60, whole%60)
}

// duration is a length as "2 h 14 min", or minutes alone under an hour.
func duration(seconds float64) string {
	whole := int(seconds / 60)
	if whole >= 60 {
		return fmt.Sprintf("%d h %d min", whole/60, whole%60)
	}
	return fmt.Sprintf("%d min", whole)
}

func gigabytes(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/1e9) }

func megabytes(bytes int64) string { return fmt.Sprintf("%d MB", (bytes+500_000)/1_000_000) }
