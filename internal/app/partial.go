package app

import (
	"context"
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
