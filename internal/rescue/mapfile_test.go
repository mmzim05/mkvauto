package rescue

import (
	"strings"
	"testing"
)

const sampleMap = `# Mapfile. Created by GNU ddrescue version 1.30
# Command line: ddrescue -n -b2048 /dev/sr0 disc.iso disc.map
# current_pos  current_status  current_pass
0x00003000     +               1
#      pos        size  status
0x00000000  0x00001000  +
0x00001000  0x00000800  -
0x00001800  0x00000800  +
0x00002000  0x00000800  /
0x00002800  0x00000800  ?
`

func TestParseMapCountsWhatWasRead(t *testing.T) {
	stats, err := ParseMap(strings.NewReader(sampleMap))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 12288 || stats.Finished != 6144 {
		t.Fatalf("total %d finished %d; want 12288 and 6144",
			stats.Total, stats.Finished)
	}
	if stats.Bad != 2048 || stats.Pending != 4096 {
		t.Fatalf("bad %d pending %d; want 2048 and 4096",
			stats.Bad, stats.Pending)
	}
	if got := stats.Rescued(); got != 50 {
		t.Fatalf("rescued %v%%; want 50%%", got)
	}
}

func TestParseMapJoinsNeighbouringUnreadAreas(t *testing.T) {
	stats, err := ParseMap(strings.NewReader(sampleMap))
	if err != nil {
		t.Fatal(err)
	}
	want := []Range{{Start: 0x1000, End: 0x1800}, {Start: 0x2000, End: 0x3000}}
	if len(stats.Unread) != len(want) {
		t.Fatalf("unread %v; want %v", stats.Unread, want)
	}
	for i := range want {
		if stats.Unread[i] != want[i] {
			t.Fatalf("unread %v; want %v", stats.Unread, want)
		}
	}
}

func TestParseMapRejectsATruncatedLine(t *testing.T) {
	_, err := ParseMap(strings.NewReader("0x0 + 1\n0x0 0x10\n"))
	if err == nil {
		t.Fatal("want an error for a line with no status")
	}
}
