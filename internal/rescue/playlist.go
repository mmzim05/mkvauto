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
	if len(playlist) < 20 || string(playlist[:4]) != "MPLS" {
		return nil, fmt.Errorf("playlist: not an MPLS file")
	}
	items, err := playItemClips(playlist)
	if err != nil {
		return nil, err
	}
	table := int(binary.BigEndian.Uint32(playlist[12:]))
	if table+6 > len(playlist) {
		return nil, fmt.Errorf("playlist: the mark table is past the end")
	}
	count := int(binary.BigEndian.Uint16(playlist[table+4:]))
	if table+6+markSize*count > len(playlist) {
		return nil, fmt.Errorf("playlist: the mark table is cut short")
	}
	var chapters Chapters
	number := 0
	for i := 0; i < count; i++ {
		entry := playlist[table+6+markSize*i:]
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
	at := int(binary.BigEndian.Uint32(playlist[8:]))
	if at+10 > len(playlist) {
		return nil, fmt.Errorf("playlist: the play items are past the end")
	}
	count := int(binary.BigEndian.Uint16(playlist[at+6:]))
	at += 10
	clips := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if at+7 > len(playlist) {
			return nil, fmt.Errorf("playlist: play item %d is cut short", i)
		}
		clips = append(clips, string(playlist[at+2:at+7]))
		at += 2 + int(binary.BigEndian.Uint16(playlist[at:]))
	}
	return clips, nil
}
