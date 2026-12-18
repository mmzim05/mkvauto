package rescue

import (
	"encoding/binary"
	"testing"
)

// buildPlaylist writes a playlist (MPLS) of play items, each naming a clip,
// and chapter marks: type 1 is a chapter, 2 a link point; times are in
// seconds on the clip's own timeline.
func buildPlaylist(clips []string, marks []mark) []byte {
	items := make([]PlayItem, len(clips))
	for i, clip := range clips {
		items[i] = PlayItem{Clip: clip, In: 1, Out: 10}
	}
	return buildTimedPlaylist(items, marks)
}

// buildTimedPlaylist is buildPlaylist with each play item's in and out
// times (seconds of the clip's clock).
func buildTimedPlaylist(clips []PlayItem, marks []mark) []byte {
	items := binary.BigEndian.AppendUint32(nil, 0)
	items = append(items, 0, 0)
	items = binary.BigEndian.AppendUint16(items, uint16(len(clips)))
	items = binary.BigEndian.AppendUint16(items, 0)
	for _, clip := range clips {
		body := append([]byte(clip.Clip), []byte("M2TS")...)
		body = append(body, 0, 5, 0) // connection condition 5: seamless
		body = binary.BigEndian.AppendUint32(body, uint32(clip.In*45000))
		body = binary.BigEndian.AppendUint32(body, uint32(clip.Out*45000))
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

// twoClips is a film in two clips: 00800 plays 100 s to 400 s of its clock,
// 00801 plays 5 s to 305 s. Chapters at 150 s and 300 s of the first clip
// and at 50 s of the second.
func twoClips() []byte {
	return buildTimedPlaylist(
		[]PlayItem{{Clip: "00800", In: 100, Out: 400}, {Clip: "00801", In: 5, Out: 305}},
		[]mark{{kind: 1, item: 0, time: 150}, {kind: 2, item: 0, time: 200},
			{kind: 1, item: 0, time: 300}, {kind: 1, item: 1, time: 50}})
}

func TestPlayItemsListTheClipsWithTheirTimes(t *testing.T) {
	items, err := ParsePlayItems(twoClips())
	if err != nil {
		t.Fatal(err)
	}
	want := []PlayItem{{Clip: "00800", In: 100, Out: 400}, {Clip: "00801", In: 5, Out: 305}}
	if len(items) != 2 || items[0] != want[0] || items[1] != want[1] {
		t.Fatalf("items = %+v, want %+v", items, want)
	}
	offsets := Offsets(items)
	if offsets[0] != 0 || offsets[1] != 300 {
		t.Fatalf("offsets = %v, want 0 and 300", offsets)
	}
}

func TestPlaylistChaptersCountFromTheStartOfThePlaylist(t *testing.T) {
	chapters, err := PlaylistChapters(twoClips())
	if err != nil {
		t.Fatal(err)
	}
	// 150 s in the first clip is 50 s in; the second clip starts at 300 s
	// and its mark at 50 s of the clip's clock is 45 s into it.
	want := Chapters{{Number: 1, Time: 50}, {Number: 2, Time: 200}, {Number: 3, Time: 345}}
	if len(chapters) != 3 || chapters[0] != want[0] || chapters[1] != want[1] ||
		chapters[2] != want[2] {
		t.Fatalf("chapters = %+v, want %+v", chapters, want)
	}
}

func TestOnlyPlayItemKeepsOneClipWithItsOwnMarks(t *testing.T) {
	only, err := OnlyPlayItem(twoClips(), 1)
	if err != nil {
		t.Fatal(err)
	}
	items, err := ParsePlayItems(only)
	if err != nil || len(items) != 1 || items[0].Clip != "00801" ||
		items[0].In != 5 || items[0].Out != 305 {
		t.Fatalf("items = %+v, %v; want the second clip alone", items, err)
	}
	chapters, err := PlaylistChapters(only)
	if err != nil || len(chapters) != 1 || chapters[0].Time != 45 {
		t.Fatalf("chapters = %+v, %v; want the one mark of the clip", chapters, err)
	}
	if only[0] != 'M' || binary.BigEndian.Uint32(only[16:]) != 0 {
		t.Fatal("the playlist still points at extension data")
	}
	// The item starts the playlist now: connection condition 1, not 5.
	spans, err := playItemSpans(only)
	if err != nil || only[spans[0][0]+playItemFlags]&0x0f != 1 {
		t.Fatalf("connection condition = %d, want 1", only[spans[0][0]+playItemFlags]&0x0f)
	}
}

func TestOnlyPlayItemRefusesAMissingItemAndSeveralAngles(t *testing.T) {
	if _, err := OnlyPlayItem(twoClips(), 2); err == nil {
		t.Error("an item past the end was accepted")
	}
	angled := twoClips()
	spans, _ := playItemSpans(angled)
	angled[spans[0][0]+playItemFlags] |= multiAngle
	if _, err := OnlyPlayItem(angled, 0); err == nil {
		t.Error("a multi angle item was accepted")
	}
}
