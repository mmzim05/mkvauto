package rescue

import (
	"encoding/binary"
	"testing"
)

// buildPlaylist writes a playlist (MPLS) of play items, each naming a clip,
// and chapter marks: type 1 is a chapter, 2 a link point; times are in
// seconds on the clip's own timeline.
func buildPlaylist(clips []string, marks []mark) []byte {
	items := binary.BigEndian.AppendUint32(nil, 0)
	items = append(items, 0, 0)
	items = binary.BigEndian.AppendUint16(items, uint16(len(clips)))
	items = binary.BigEndian.AppendUint16(items, 0)
	for _, clip := range clips {
		body := append([]byte(clip), []byte("M2TS")...)
		body = append(body, 0, 1, 0)
		body = binary.BigEndian.AppendUint32(body, 45000)
		body = binary.BigEndian.AppendUint32(body, 450000)
		body = append(body, make([]byte, 20)...)
		items = binary.BigEndian.AppendUint16(items, uint16(len(body)))
		items = append(items, body...)
	}
	binary.BigEndian.PutUint32(items, uint32(len(items)-4))
	table := binary.BigEndian.AppendUint32(nil, 0)
	table = binary.BigEndian.AppendUint16(table, uint16(len(marks)))
	for _, m := range marks {
		table = append(table, 0, m.kind)
		table = binary.BigEndian.AppendUint16(table, uint16(m.item))
		table = binary.BigEndian.AppendUint32(table, uint32(m.time*45000))
		table = append(table, 0xff, 0xff, 0, 0, 0, 0)
	}
	binary.BigEndian.PutUint32(table, uint32(len(table)-4))
	header := append([]byte("MPLS0200"), make([]byte, 32)...)
	binary.BigEndian.PutUint32(header[8:], 40)
	binary.BigEndian.PutUint32(header[12:], uint32(40+len(items)))
	return append(append(header, items...), table...)
}

func TestChapterTimesAreTheEntryMarksOfTheClip(t *testing.T) {
	playlist := buildPlaylist([]string{"00001", "00800"}, []mark{
		{kind: 1, item: 0, time: 5},
		{kind: 1, item: 1, time: 100},
		{kind: 2, item: 1, time: 150},
		{kind: 1, item: 1, time: 400.5},
	})
	chapters, err := ParseChapters(playlist, "00800")
	if err != nil {
		t.Fatal(err)
	}
	want := []Chapter{{Number: 2, Time: 100}, {Number: 3, Time: 400.5}}
	if len(chapters) != len(want) || chapters[0] != want[0] || chapters[1] != want[1] {
		t.Fatalf("chapters %v; want %v", chapters, want)
	}
}

func TestChapterAtIsTheLastOneThatStartedBefore(t *testing.T) {
	chapters := Chapters{{Number: 1, Time: 10}, {Number: 2, Time: 300}, {Number: 3, Time: 600}}
	if got := chapters.At(300); got != 2 {
		t.Fatalf("at 300: chapter %d; want 2", got)
	}
	if got := chapters.At(599.9); got != 2 {
		t.Fatalf("at 599.9: chapter %d; want 2", got)
	}
	if got := chapters.At(5); got != 0 {
		t.Fatalf("before the first chapter: %d; want 0", got)
	}
}
