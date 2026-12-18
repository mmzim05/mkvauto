package rescue

// Span is a stretch of the film on the disc's own timeline, in seconds.
type Span struct {
	Start float64
	End   float64
	// Item is the clip (play item) the stretch is from; stretches of
	// different clips that follow on within SeamlessSlack have no gap
	// between them.
	Item int
}

// SeamlessSlack is how far apart, in seconds, the end of one clip and the
// start of the next can be and still count as one picture: the next clip's
// first keyframe is cut in place.
const SeamlessSlack = 1.0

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
	// pair is the number of the segment after the gap, for the run that
	// measured it.
	pair int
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
// order and on the disc's timeline. The join of two clips is no gap unless
// film is missing there.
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
		lost := span.Start - spans[i-1].End
		if span.Item != spans[i-1].Item && lost <= SeamlessSlack {
			report.Length -= max(lost, 0)
			continue
		}
		gap := Gap{
			DiscAt:   spans[i-1].End,
			JoinedAt: report.JoinedLength - (span.End - span.Start),
			Lost:     lost,
			pair:     i,
		}
		report.Gaps = append(report.Gaps, gap)
		report.Lost += gap.Lost
		report.Longest = max(report.Longest, gap.Lost)
	}
	return report
}
