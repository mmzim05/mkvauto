package profile

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// pgsSegment builds one PGS segment.
func pgsSegment(kind byte, body []byte) []byte {
	segment := []byte{'P', 'G', 0, 0, 0, 0, 0, 0, 0, 0, kind, 0, 0}
	binary.BigEndian.PutUint16(segment[11:], uint16(len(body)))
	return append(segment, body...)
}

// presentation builds a presentation composition with one object per flag.
func presentation(flags ...byte) []byte {
	body := make([]byte, 11)
	body[10] = byte(len(flags))
	for _, flag := range flags {
		object := []byte{0, 1, 0, flag, 0, 0, 0, 0}
		if flag&0x80 != 0 {
			object = append(object, 0, 0, 0, 0, 0, 0, 0, 0)
		}
		body = append(body, object...)
	}
	return pgsSegment(0x16, body)
}

func TestCountCaptionsFindsForcedOnes(t *testing.T) {
	var sup bytes.Buffer
	sup.Write(presentation(0))    // a plain caption
	sup.Write(presentation())     // clears the screen: not a caption
	sup.Write(presentation(0x40)) // forced
	sup.Write(pgsSegment(0x15, []byte{1, 2, 3}))
	sup.Write(presentation(0x80, 0x40)) // cropped first object, forced second
	shown, forced, err := countCaptions(&sup)
	if err != nil || shown != 3 || forced != 2 {
		t.Errorf("countCaptions = %d shown, %d forced, %v; want 3, 2", shown, forced, err)
	}
	if _, _, err := countCaptions(strings.NewReader("not a subtitle stream")); err == nil {
		t.Error("junk counted")
	}
}

func TestChooseSubtitles(t *testing.T) {
	english := func(captions, forced int) SubtitleTrack {
		return SubtitleTrack{Language: "eng", Codec: "hdmv_pgs_subtitle",
			Captions: captions, Forced: forced}
	}
	french := SubtitleTrack{Language: "fra", Codec: "hdmv_pgs_subtitle"}
	cases := []struct {
		name                 string
		audio                string
		tracks               []SubtitleTrack
		wantDefault, wantSet int
		wantArgs             string
	}{
		{"foreign film shows English", "arc", []SubtitleTrack{english(639, 0)},
			1, 0, "--subtitle 1 --subtitle-default=1"},
		{"forced captions get their own track", "eng",
			[]SubtitleTrack{english(1900, 0), french, english(1950, 120)},
			0, 3, "--subtitle 1,2,3,3 --subtitle-forced=4 --subtitle-default=4"},
		{"short English track is forced-only", "eng",
			[]SubtitleTrack{english(1500, 0), english(90, 0)},
			2, 0, "--subtitle 1,2 --subtitle-default=2"},
		{"English film, no foreign parts", "eng",
			[]SubtitleTrack{english(1257, 0), english(807, 0)}, 0, 0, "--all-subtitles"},
		{"no English subtitles", "eng", []SubtitleTrack{french}, 0, 0, "--all-subtitles"},
	}
	for _, c := range cases {
		settings := Settings{}
		chooseSubtitles(&Analysis{AudioLanguage: c.audio, Subtitles: c.tracks}, &settings)
		if settings.SubtitleDefault != c.wantDefault || settings.SubtitleForcedFrom != c.wantSet {
			t.Errorf("%s: default %d, forced from %d; want %d, %d", c.name,
				settings.SubtitleDefault, settings.SubtitleForcedFrom, c.wantDefault, c.wantSet)
		}
		if got := strings.Join(settings.subtitleArgs(nil), " "); got != c.wantArgs {
			t.Errorf("%s: args %q, want %q", c.name, got, c.wantArgs)
		}
		if len(settings.Reasons) != 1 {
			t.Errorf("%s: reasons %v", c.name, settings.Reasons)
		}
	}
	unplanned := Settings{SubtitleTracks: []string{"eng", "fra"}}
	if got := strings.Join(unplanned.subtitleArgs([]string{"eng"}), " "); got !=
		"--all-subtitles --subtitle-lang-list eng" {
		t.Errorf("language list ignored: %q", got)
	}
	limited := Settings{SubtitleTracks: []string{"fra", "eng", "eng"},
		SubtitleDefault: 3}
	if got := strings.Join(limited.subtitleArgs([]string{"eng"}), " "); got !=
		"--subtitle 2,3 --subtitle-default=2" {
		t.Errorf("default with a language list: %q", got)
	}
	forced := Settings{SubtitleTracks: []string{"fra", "eng"},
		SubtitleForcedFrom: 2}
	if got := strings.Join(forced.subtitleArgs([]string{"eng"}), " "); got !=
		"--subtitle 2,2 --subtitle-forced=2 --subtitle-default=2" {
		t.Errorf("forced with a language list: %q", got)
	}
	aramaic := Settings{AudioLanguage: "arc"}
	if got := strings.Join(aramaic.Args([]string{"eng"}, nil), " "); !strings.Contains(got,
		"--audio-lang-list eng,arc") {
		t.Errorf("film's own audio dropped: %q", got)
	}
}
