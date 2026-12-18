package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MakeMKV deletes the file of a title it fails to save, however much of the
// film it had read (a disc with a few unreadable sectors loses everything
// at 100%). keepPartial hard-links the growing file as soon as it appears:
// the link and MakeMKV's file are one file, so what MakeMKV had written
// when it deleted its name stays under ours.
type partialRip struct {
	link string
	done chan struct{}
}

// keepPartial watches staging for the title's file and links it as link.
func keepPartial(ctx context.Context, staging, link string) *partialRip {
	p := &partialRip{link: link, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		for {
			if matches, _ := filepath.Glob(filepath.Join(staging, "*.mkv")); len(matches) > 0 {
				os.Remove(link)
				if err := os.Link(matches[0], link); err == nil {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
	return p
}

// leave ends the watch and keeps the link as it is: the rip goes on in a
// process of its own and the next session links it again.
func (p *partialRip) leave(cancel context.CancelFunc) {
	cancel()
	<-p.done
}

// finish ends the watch. A rip that worked needs no partial copy; a failed
// one keeps it, renamed to keep (a visible name beside the library), and
// finish returns its path and size, or "" when nothing was linked.
func (p *partialRip) finish(cancel context.CancelFunc, keepIt bool, keep string) (string, int64) {
	cancel()
	<-p.done
	info, err := os.Stat(p.link)
	if err != nil {
		return "", 0
	}
	if !keepIt || info.Size() == 0 {
		os.Remove(p.link)
		return "", 0
	}
	if err := fixUnfinalized(p.link); err != nil {
		return "", 0 // not a MakeMKV file we can repair: nothing worth keeping
	}
	if err := os.Rename(p.link, keep); err != nil {
		return p.link, info.Size()
	}
	return keep, info.Size()
}

// partialName is the visible file name a failed rip's partial copy keeps.
func partialName(discName string) string {
	name := strings.NewReplacer("/", "-", "\\", "-").Replace(discName)
	return name + " - Partial.mkv"
}

// MakeMKV overwrites the start of its Matroska file with the text "This
// file was not properly finalized" and writes the real header only when the
// title is done, so a file that was never finished opens in no player. The
// track list (a Tracks element) is already in the file, a few KB in, and
// the clusters follow it; a Matroska header, a Segment of unknown size and
// a Void element over the gap make it a file ffmpeg and players read.
var (
	tracksID  = []byte{0x16, 0x54, 0xae, 0x6b}
	notFinal  = []byte("This file was not properly finalized")
	ebmlStart = []byte{0x1a, 0x45, 0xdf, 0xa3}
)

// matroskaHeader is the EBML header of a Matroska file followed by the
// start of a Segment whose size is unknown.
func matroskaHeader() []byte {
	element := func(id []byte, payload []byte) []byte {
		out := append(append([]byte{}, id...), 0x80|byte(len(payload)))
		return append(out, payload...)
	}
	var body []byte
	body = append(body, element([]byte{0x42, 0x86}, []byte{1})...) // EBMLVersion
	body = append(body, element([]byte{0x42, 0xf7}, []byte{1})...) // EBMLReadVersion
	body = append(body, element([]byte{0x42, 0xf2}, []byte{4})...) // EBMLMaxIDLength
	body = append(body, element([]byte{0x42, 0xf3}, []byte{8})...) // EBMLMaxSizeLength
	body = append(body, element([]byte{0x42, 0x82}, []byte("matroska"))...)
	body = append(body, element([]byte{0x42, 0x87}, []byte{4})...) // DocTypeVersion
	body = append(body, element([]byte{0x42, 0x85}, []byte{2})...) // DocTypeReadVersion
	header := element(ebmlStart, body)
	// Segment, size unknown.
	return append(header, 0x18, 0x53, 0x80, 0x67, 0x01, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff)
}

// fixUnfinalized repairs, in place, the header of a Matroska file MakeMKV
// never finalized. A finished file is left alone.
func fixUnfinalized(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	head := make([]byte, 64*1024)
	n, err := io.ReadFull(file, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return err
	}
	head = head[:n]
	if bytes.HasPrefix(head, ebmlStart) {
		return nil
	}
	if !bytes.HasPrefix(head, notFinal) {
		return fmt.Errorf("%s: not a MakeMKV file in progress", path)
	}
	tracks := bytes.Index(head, tracksID)
	header := matroskaHeader()
	// A Void element (id 0xEC, 2-byte size) fills the gap before Tracks.
	gap := tracks - len(header)
	if tracks < 0 || gap < 3 || gap-3 > 0x3fff {
		return fmt.Errorf("%s: no track list found to repair", path)
	}
	void := []byte{0xec, 0x40 | byte((gap-3)>>8), byte(gap - 3)}
	fill := append(append(header, void...), make([]byte, gap-3)...)
	_, err = file.WriteAt(fill, 0)
	return err
}
