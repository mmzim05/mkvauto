package rescue

import (
	"encoding/binary"
	"testing"
)

// buildClip writes a clip info (CLPI) file whose entry point map has one
// video entry point at each given source packet, as a disc muxer does:
// coarse entries start a new group when the fine fields would overflow.
func buildClip(points []EntryPoint) []byte {
	type coarse struct {
		firstFine int
		pts       uint64
		spn       uint32
	}
	var coarses []coarse
	var fines []uint32
	for i, point := range points {
		pts := uint64(point.Time * 45000)
		if len(coarses) == 0 {
			coarses = append(coarses, coarse{firstFine: 0,
				pts: pts >> 19 << 1, spn: point.SPN &^ 0x1ffff})
		}
		last := &coarses[len(coarses)-1]
		finePTS := pts - last.pts<<18
		if finePTS >= 1<<19 || point.SPN-last.spn >= 1<<17 {
			coarses = append(coarses, coarse{firstFine: i,
				pts: pts >> 19 << 1, spn: point.SPN &^ 0x1ffff})
			last = &coarses[len(coarses)-1]
			finePTS = pts - last.pts<<18
		}
		fines = append(fines, uint32(finePTS>>8)<<17|(point.SPN-last.spn))
	}
	// EP_map_for_one_stream_PID: where the fine table starts, the coarse
	// entries, then the fine entries.
	stream := binary.BigEndian.AppendUint32(nil, uint32(4+8*len(coarses)))
	for _, c := range coarses {
		stream = binary.BigEndian.AppendUint32(stream, uint32(c.firstFine)<<14|uint32(c.pts&0x3fff))
		stream = binary.BigEndian.AppendUint32(stream, c.spn)
	}
	for _, fine := range fines {
		stream = binary.BigEndian.AppendUint32(stream, fine)
	}
	// EP_map: one PID entry of 12 bytes, then the stream's table.
	epMap := []byte{0, 1, 0x10, 0x11}
	counts := uint64(1)<<34 | uint64(len(coarses))<<18 | uint64(len(fines))
	epMap = binary.BigEndian.AppendUint16(epMap, uint16(counts>>32))
	epMap = binary.BigEndian.AppendUint32(epMap, uint32(counts))
	epMap = binary.BigEndian.AppendUint32(epMap, 14)
	epMap = append(epMap, stream...)
	cpi := binary.BigEndian.AppendUint32(nil, uint32(2+len(epMap)))
	cpi = append(cpi, 0, 1)
	cpi = append(cpi, epMap...)
	header := append([]byte("HDMV0200"), make([]byte, 32)...)
	binary.BigEndian.PutUint32(header[16:], 40)
	return append(header, cpi...)
}

func TestEntryPointsReadsTheMapOfAClip(t *testing.T) {
	points := []EntryPoint{{Time: 0, SPN: 0}, {Time: 0.5, SPN: 900},
		{Time: 10.25, SPN: 40000}, {Time: 30, SPN: 135000},
		{Time: 3600, SPN: 9000000}}
	got, err := ParseEntryPoints(buildClip(points))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(points) {
		t.Fatalf("entry points %v; want %v", got, points)
	}
	for i, want := range points {
		if got[i].SPN != want.SPN || got[i].Time < want.Time-0.006 || got[i].Time > want.Time {
			t.Fatalf("entry point %d is %v; want %v", i, got[i], want)
		}
	}
}

func TestEntryPointsRejectsAFileThatIsNotAClip(t *testing.T) {
	if _, err := ParseEntryPoints([]byte("not a clip info file at all, sorry")); err == nil {
		t.Fatal("want an error")
	}
}

func TestTimeAtFindsTheFirstEntryPointFromAnOffset(t *testing.T) {
	points := EntryPoints{{Time: 0, SPN: 0}, {Time: 2, SPN: 1000}, {Time: 4, SPN: 2000}}
	// Byte 192*1000 is exactly the second entry point; one byte on, the third.
	if got, ok := points.TimeAt(192 * 1000); !ok || got != 2 {
		t.Fatalf("at the entry point: %v %v; want 2", got, ok)
	}
	if got, ok := points.TimeAt(192*1000 + 1); !ok || got != 4 {
		t.Fatalf("after it: %v %v; want 4", got, ok)
	}
	if _, ok := points.TimeAt(192*2000 + 1); ok {
		t.Fatal("past the last entry point there is no time")
	}
}
