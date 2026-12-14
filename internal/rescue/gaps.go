package rescue

// Span is a stretch of the film on the disc's own timeline, in seconds.
type Span struct {
	Start float64
	End   float64
}

// Gap is film the disc could not give.
type Gap struct {
	// DiscAt is where the gap starts on the disc's timeline; JoinedAt is
	// where the joined file jumps over it.
	DiscAt   float64 `json:"disc_at"`
	JoinedAt float64 `json:"joined_at"`
	// Lost is the length of the gap in seconds.
	Lost float64 `json:"lost"`
	// FilmAt is where the gap starts by the film's own clock (the disc's
	// clock less where the film starts), the time a player shows.
	FilmAt float64 `json:"film_at"`
	// Chapter is the chapter the gap starts in (0: not known), Bytes how
	// much of the stream is missing, DecodeErrors how many errors the
	// joined file gives on decoding 10 s around the join.
	Chapter      int   `json:"chapter"`
	Bytes        int64 `json:"bytes"`
	DecodeErrors int   `json:"decode_errors"`
}

// GapReport is the film lost between the segments.
type GapReport struct {
	Gaps []Gap `json:"gaps"`
	// Lost is the sum of the gaps and Longest the biggest one.
	Lost    float64 `json:"lost"`
	Longest float64 `json:"longest"`
	// Length is the film's length on the disc, JoinedLength what is left.
	Length       float64 `json:"length"`
	JoinedLength float64 `json:"joined_length"`
}

// LostPercent is the share of the film that is lost.
func (r GapReport) LostPercent() float64 {
	if r.Length == 0 {
		return 0
	}
	return 100 * r.Lost / r.Length
}

// Gaps measures the time between neighbouring segments, which are in
// order and on the disc's timeline.
func Gaps(spans []Span) GapReport {
	var report GapReport
	if len(spans) == 0 {
		return report
	}
	report.Length = spans[len(spans)-1].End - spans[0].Start
	for i, span := range spans {
		report.JoinedLength += span.End - span.Start
		if i == 0 {
			continue
		}
		gap := Gap{
			DiscAt:   spans[i-1].End,
			JoinedAt: report.JoinedLength - (span.End - span.Start),
			Lost:     span.Start - spans[i-1].End,
		}
		report.Gaps = append(report.Gaps, gap)
		report.Lost += gap.Lost
		report.Longest = max(report.Longest, gap.Lost)
	}
	return report
}
