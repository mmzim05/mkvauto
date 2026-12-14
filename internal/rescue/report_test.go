package rescue

import (
	"strings"
	"testing"
)

func TestTextTellsWhereTheFilmIsLost(t *testing.T) {
	result := &Result{
		Disc: MapStats{Total: 42_600_000_000, Finished: 42_000_000_000,
			Bad: 400_000_000, Pending: 200_000_000,
			Unread: []Range{{Start: 1, End: 2}, {Start: 5, End: 6}}},
		Passes: []Pass{{Name: "first pass", Seconds: 8040}, {Name: "retry", Seconds: 7200}},
		Gaps: GapReport{
			Length: 5149, JoinedLength: 5086, Lost: 63, Longest: 41.5,
			Gaps: []Gap{
				{DiscAt: 2808.7, FilmAt: 2797.1, JoinedAt: 2797.1, Lost: 7.3,
					Chapter: 11, Bytes: 34_000_000, DecodeErrors: 0},
				{DiscAt: 3029.2, FilmAt: 3017.6, JoinedAt: 3001.7, Lost: 41.5,
					Chapter: 12, Bytes: 220_000_000, DecodeErrors: 2},
			},
		},
		Dropped:  []string{"audio ac3 fra: in 1 of 5 segments"},
		Warnings: []string{"MakeMKV could not rip bytes 1 to 2 of 00800.m2ts"},
	}
	want := `Disc: 98.6% read (42.0 GB of 42.6 GB); 2 areas unread, 0.6 GB. Read in 2 h 14 min, retried for 2 h 0 min.
Film: 85 min 49 s on the disc; 1 min 3 s lost (1.2%) in 2 gaps, the longest 41.5 s.
Gaps (film time is the disc's clock):
  1. at 46:37, chapter 11: 7.3 s lost, 34 MB unreadable. No decode errors at the join.
  2. at 50:17, chapter 12: 41.5 s lost, 220 MB unreadable. 2 decode errors at the join.
Tracks missing from part of the film:
  audio ac3 fra: in 1 of 5 segments
Warnings:
  MakeMKV could not rip bytes 1 to 2 of 00800.m2ts
`
	if got := result.Text(); got != want {
		t.Fatalf("report:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextOfAFilmWithNoGapsSaysSo(t *testing.T) {
	result := &Result{Disc: MapStats{Total: 100, Finished: 100},
		Gaps: GapReport{Length: 60, JoinedLength: 60}}
	if got := result.Text(); !strings.Contains(got, "Film: 1 min 0 s on the disc; nothing lost.") {
		t.Fatalf("report:\n%s", got)
	}
}
