package rescue

import (
	"encoding/binary"
	"fmt"
	"sort"
)

// packetSize is a source packet: 4 bytes of arrival time and a 188-byte
// transport stream packet.
const packetSize = 192

// EntryPoint is a place a player can start decoding: the source packet
// where a keyframe starts and its time in the film, in seconds.
type EntryPoint struct {
	Time float64 `json:"time"`
	SPN  uint32  `json:"spn"`
}

// EntryPoints is a clip's entry point map, in order. The disc's clip info
// file holds it in the clear, so it dates a stretch of an encrypted stream
// without reading the stream.
type EntryPoints []EntryPoint

// TimeAt is the film time of the first entry point at or after a byte
// offset in the stream file.
func (points EntryPoints) TimeAt(offset int64) (float64, bool) {
	first := sort.Search(len(points), func(i int) bool {
		return int64(points[i].SPN)*packetSize >= offset
	})
	if first == len(points) {
		return 0, false
	}
	return points[first].Time, true
}

// ParseEntryPoints reads the video entry points of a clip info (CLPI)
// file: the coarse and fine tables of its first video stream, which hold
// each keyframe's time (45 kHz) and source packet number in pieces.
func ParseEntryPoints(clip []byte) (EntryPoints, error) {
	if len(clip) < 40 || string(clip[:4]) != "HDMV" {
		return nil, fmt.Errorf("clip info: not an HDMV clip info file")
	}
	epMap := int(binary.BigEndian.Uint32(clip[16:])) + 6
	if epMap+2 > len(clip) {
		return nil, fmt.Errorf("clip info: the entry point map is past the end")
	}
	streams := int(clip[epMap+1])
	for i := 0; i < streams; i++ {
		entry := epMap + 2 + 12*i
		if entry+12 > len(clip) {
			break
		}
		// 10 reserved bits, the stream type (4), then the coarse (16)
		// and fine (18) entry counts.
		bits := uint64(binary.BigEndian.Uint16(clip[entry+2:]))<<32 |
			uint64(binary.BigEndian.Uint32(clip[entry+4:]))
		if bits>>34&0xf != 1 {
			continue
		}
		table := epMap + int(binary.BigEndian.Uint32(clip[entry+8:]))
		return readEntryTable(clip, table, int(bits>>18&0xffff), int(bits&0x3ffff))
	}
	return nil, fmt.Errorf("clip info: no video entry point map")
}

// readEntryTable reads the coarse and fine entries of one stream at table.
func readEntryTable(clip []byte, table, coarseCount, fineCount int) (EntryPoints, error) {
	coarseAt := table + 4
	fineAt := table + int(binary.BigEndian.Uint32(clip[table:]))
	if coarseAt+8*coarseCount > len(clip) || fineAt+4*fineCount > len(clip) || coarseCount == 0 {
		return nil, fmt.Errorf("clip info: the entry point tables are cut short")
	}
	points := make(EntryPoints, 0, fineCount)
	coarse := 0
	for fine := 0; fine < fineCount; fine++ {
		// The coarse entry in force is the last one that starts at or
		// before this fine entry.
		for coarse+1 < coarseCount && int(binary.BigEndian.Uint32(
			clip[coarseAt+8*(coarse+1):])>>14) <= fine {
			coarse++
		}
		head := binary.BigEndian.Uint32(clip[coarseAt+8*coarse:])
		spnCoarse := binary.BigEndian.Uint32(clip[coarseAt+8*coarse+4:])
		entry := binary.BigEndian.Uint32(clip[fineAt+4*fine:])
		// Fine: angle flag (1), end offset (3), time (11), packet (17).
		ticks := uint64(head&0x3ffe)<<18 + uint64(entry>>17&0x7ff)<<8
		points = append(points, EntryPoint{
			Time: float64(ticks) / 45000,
			SPN:  spnCoarse&^0x1ffff + entry&0x1ffff,
		})
	}
	return points, nil
}
