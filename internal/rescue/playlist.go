package rescue

import (
	"encoding/binary"
	"fmt"
)

// markSize is a playlist mark: reserved, type, play item, time (45 kHz),
// stream PID and duration.
const markSize = 14

// mark is a playlist mark, as the tests build it.
type mark struct {
	kind byte
	item int
	time float64
}

// Chapter is a chapter of the film: its number in the playlist and where
// it starts on the clip's timeline, in seconds.
type Chapter struct {
	Number int     `json:"number"`
	Time   float64 `json:"time"`
}

// Chapters are the chapters of a clip, in order.
type Chapters []Chapter

// At is the number of the chapter a time falls in (0: before the first).
func (chapters Chapters) At(time float64) int {
	number := 0
	for _, chapter := range chapters {
		if chapter.Time > time {
			break
		}
		number = chapter.Number
	}
	return number
}

// ParseChapters reads the chapters (entry marks) of a playlist (MPLS file)
// that start inside the named clip, such as "00800". Numbers count the
// playlist's chapters from 1, whatever clip they are in.
func ParseChapters(playlist []byte, clip string) (Chapters, error) {
	items, err := playItemClips(playlist)
	if err != nil {
		return nil, err
	}
	marks, err := readMarks(playlist)
	if err != nil {
		return nil, err
	}
	var chapters Chapters
	number := 0
	for _, entry := range marks {
		if entry[1] != 1 {
			continue
		}
		number++
		item := int(binary.BigEndian.Uint16(entry[2:]))
		if item < len(items) && items[item] == clip {
			ticks := binary.BigEndian.Uint32(entry[4:])
			chapters = append(chapters, Chapter{Number: number, Time: float64(ticks) / 45000})
		}
	}
	return chapters, nil
}

// playItemClips returns the clip name of each play item of a playlist.
func playItemClips(playlist []byte) ([]string, error) {
	items, err := ParsePlayItems(playlist)
	if err != nil {
		return nil, err
	}
	clips := make([]string, len(items))
	for i, item := range items {
		clips[i] = item.Clip
	}
	return clips, nil
}

// PlayItem is one clip of a playlist, played from In to Out, in seconds
// of the clip's own clock.
type PlayItem struct {
	Clip    string  `json:"clip"`
	In, Out float64 `json:"-"`
}

// Length is how long the item plays.
func (item PlayItem) Length() float64 { return item.Out - item.In }

// Offsets are where each play item starts on the playlist's own
// timeline: the sum of the lengths before it.
func Offsets(items []PlayItem) []float64 {
	offsets := make([]float64, len(items))
	for i := 1; i < len(items); i++ {
		offsets[i] = offsets[i-1] + items[i-1].Length()
	}
	return offsets
}

// playItemSize and the offsets in a play item: its length, the clip name,
// the codec, flags (connection condition in the low nibble, multi angle
// at 0x10), STC id, then the in and out times (45 kHz).
const (
	playItemFlags = 12
	playItemIn    = 14
	playItemOut   = 18
	playItemMin   = 22
	multiAngle    = 0x10
)

// playItemSpans returns where each play item of a playlist starts and ends
// in its bytes; the length field is part of the item.
func playItemSpans(playlist []byte) ([][2]int, error) {
	if len(playlist) < 20 || string(playlist[:4]) != "MPLS" {
		return nil, fmt.Errorf("playlist: not an MPLS file")
	}
	at := int(binary.BigEndian.Uint32(playlist[8:]))
	if at+10 > len(playlist) {
		return nil, fmt.Errorf("playlist: the play items are past the end")
	}
	count := int(binary.BigEndian.Uint16(playlist[at+6:]))
	at += 10
	spans := make([][2]int, 0, count)
	for i := 0; i < count; i++ {
		if at+playItemMin > len(playlist) {
			return nil, fmt.Errorf("playlist: play item %d is cut short", i)
		}
		end := at + 2 + int(binary.BigEndian.Uint16(playlist[at:]))
		if end > len(playlist) {
			return nil, fmt.Errorf("playlist: play item %d is cut short", i)
		}
		spans = append(spans, [2]int{at, end})
		at = end
	}
	return spans, nil
}

// ParsePlayItems reads the clips a playlist plays, in order.
func ParsePlayItems(playlist []byte) ([]PlayItem, error) {
	spans, err := playItemSpans(playlist)
	if err != nil {
		return nil, err
	}
	items := make([]PlayItem, len(spans))
	for i, span := range spans {
		item := playlist[span[0]:span[1]]
		items[i] = PlayItem{
			Clip: string(item[2:7]),
			In:   float64(binary.BigEndian.Uint32(item[playItemIn:])) / 45000,
			Out:  float64(binary.BigEndian.Uint32(item[playItemOut:])) / 45000,
		}
	}
	return items, nil
}

// PlaylistChapters reads the chapters of a whole playlist on its own
// timeline: a mark in play item n is placed after the items before it.
// Numbers count the playlist's chapters from 1.
func PlaylistChapters(playlist []byte) (Chapters, error) {
	items, err := ParsePlayItems(playlist)
	if err != nil {
		return nil, err
	}
	offsets := Offsets(items)
	marks, err := readMarks(playlist)
	if err != nil {
		return nil, err
	}
	var chapters Chapters
	for _, entry := range marks {
		if entry[1] != 1 {
			continue
		}
		item := int(binary.BigEndian.Uint16(entry[2:]))
		if item >= len(items) {
			continue
		}
		time := float64(binary.BigEndian.Uint32(entry[4:]))/45000 - items[item].In
		chapters = append(chapters, Chapter{Number: len(chapters) + 1,
			Time: offsets[item] + time})
	}
	return chapters, nil
}

// readMarks returns the playlist's marks, one slice of bytes each.
func readMarks(playlist []byte) ([][]byte, error) {
	table := int(binary.BigEndian.Uint32(playlist[12:]))
	if table+6 > len(playlist) {
		return nil, fmt.Errorf("playlist: the mark table is past the end")
	}
	count := int(binary.BigEndian.Uint16(playlist[table+4:]))
	if table+6+markSize*count > len(playlist) {
		return nil, fmt.Errorf("playlist: the mark table is cut short")
	}
	marks := make([][]byte, count)
	for i := range marks {
		marks[i] = playlist[table+6+markSize*i : table+6+markSize*(i+1)]
	}
	return marks, nil
}

// OnlyPlayItem returns a playlist that plays just item number item of
// playlist, so MakeMKV rips that one clip as the playlist's only title.
// Its marks that fall in the item stay (renumbered to item 0); sub paths
// and extension data are dropped. An item with several angles is refused.
func OnlyPlayItem(playlist []byte, item int) ([]byte, error) {
	spans, err := playItemSpans(playlist)
	if err != nil {
		return nil, err
	}
	if item < 0 || item >= len(spans) {
		return nil, fmt.Errorf("playlist: no play item %d", item)
	}
	body := append([]byte(nil), playlist[spans[item][0]:spans[item][1]]...)
	if body[playItemFlags]&multiAngle != 0 {
		return nil, fmt.Errorf("playlist: play item %d has several angles", item)
	}
	// The item now starts the playlist: no seamless join to an item before.
	body[playItemFlags] = body[playItemFlags]&0xf0 | 1
	marks, err := readMarks(playlist)
	if err != nil {
		return nil, err
	}
	start := int(binary.BigEndian.Uint32(playlist[8:]))
	items := binary.BigEndian.AppendUint32(nil, uint32(6+len(body)))
	items = binary.BigEndian.AppendUint16(items, 0) // reserved
	items = binary.BigEndian.AppendUint16(items, 1) // play items
	items = binary.BigEndian.AppendUint16(items, 0) // sub paths
	items = append(items, body...)
	table := binary.BigEndian.AppendUint32(nil, 0)
	table = binary.BigEndian.AppendUint16(table, 0)
	kept := 0
	for _, mark := range marks {
		if int(binary.BigEndian.Uint16(mark[2:])) != item {
			continue
		}
		kept++
		table = append(table, mark[:2]...)
		table = binary.BigEndian.AppendUint16(table, 0)
		table = append(table, mark[4:]...)
	}
	binary.BigEndian.PutUint16(table[4:], uint16(kept))
	binary.BigEndian.PutUint32(table, uint32(len(table)-4))
	out := append([]byte(nil), playlist[:start]...)
	binary.BigEndian.PutUint32(out[12:], uint32(start+len(items)))
	binary.BigEndian.PutUint32(out[16:], 0) // no extension data
	return append(append(out, items...), table...), nil
}
