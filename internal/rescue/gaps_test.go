package rescue

import "testing"

func TestGapsAreTheTimeBetweenSegments(t *testing.T) {
	spans := []Span{{Start: 0, End: 100}, {Start: 105, End: 200},
		{Start: 200.5, End: 300}}
	report := Gaps(spans)
	want := []Gap{
		{DiscAt: 100, JoinedAt: 100, Lost: 5, pair: 1},
		{DiscAt: 200, JoinedAt: 195, Lost: 0.5, pair: 2},
	}
	if len(report.Gaps) != len(want) {
		t.Fatalf("gaps %v; want %v", report.Gaps, want)
	}
	for i := range want {
		if report.Gaps[i] != want[i] {
			t.Fatalf("gap %d is %v; want %v", i, report.Gaps[i], want[i])
		}
	}
	if report.Lost != 5.5 || report.Longest != 5 {
		t.Fatalf("lost %v longest %v; want 5.5 and 5", report.Lost, report.Longest)
	}
	if report.Length != 300 || report.JoinedLength != 294.5 {
		t.Fatalf("length %v joined %v; want 300 and 294.5",
			report.Length, report.JoinedLength)
	}
}

func TestGapsOfOneSegmentAreNone(t *testing.T) {
	report := Gaps([]Span{{Start: 10, End: 50}})
	if len(report.Gaps) != 0 || report.Lost != 0 || report.Length != 40 {
		t.Fatalf("report %+v; want no gaps over a length of 40", report)
	}
}

func TestLostShareIsPercentOfTheFilm(t *testing.T) {
	report := Gaps([]Span{{Start: 0, End: 90}, {Start: 100, End: 200}})
	if got := report.LostPercent(); got != 5 {
		t.Fatalf("lost %v%%; want 5%%", got)
	}
}

func TestTheJoinOfTwoClipsIsNoGapButMissingFilmThereIs(t *testing.T) {
	spans := []Span{
		{Start: 0, End: 100, Item: 0},
		{Start: 105, End: 190, Item: 0},   // a gap inside the first clip
		{Start: 190.2, End: 300, Item: 1}, // the next clip follows on
		{Start: 310, End: 400, Item: 1},   // a gap inside the second clip
	}
	report := Gaps(spans)
	if len(report.Gaps) != 2 || report.Gaps[0].pair != 1 || report.Gaps[1].pair != 3 {
		t.Fatalf("gaps %+v; want the two inside clips only", report.Gaps)
	}
	if report.Lost != 15 {
		t.Fatalf("lost %v; want 15, the join counts for nothing", report.Lost)
	}
}

func TestFilmMissingAtTheEndOfAClipIsAGapEvenAtTheJoin(t *testing.T) {
	spans := []Span{{Start: 0, End: 100, Item: 0}, {Start: 130, End: 200, Item: 1}}
	report := Gaps(spans)
	if len(report.Gaps) != 1 || report.Gaps[0].Lost != 30 {
		t.Fatalf("gaps %+v; want the 30 s the first clip lost at its end", report.Gaps)
	}
}
