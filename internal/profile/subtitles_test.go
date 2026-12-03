package profile

import (
	"strings"
	"testing"
	"time"
)

func TestChooseSubtitles(t *testing.T) {
	english := func(captions, forced int) SubtitleTrack {
		return SubtitleTrack{Language: "eng", Codec: "hdmv_pgs_subtitle",
			Captions: captions, Forced: forced}
	}
	french := SubtitleTrack{Language: "fra", Codec: "hdmv_pgs_subtitle"}
	// timed gives a track captions every step, from first on.
	timed := func(track SubtitleTrack, first, step time.Duration) SubtitleTrack {
		for i := 0; i < track.Captions; i++ {
			track.Starts = append(track.Starts, first+time.Duration(i)*step)
		}
		return track
	}
	full := timed(english(1500, 0), 0, 4*time.Second)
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
			[]SubtitleTrack{full, timed(english(90, 0), 100*time.Second, 40*time.Second)},
			2, 0, "--subtitle 1,2 --subtitle-default=2"},
		{"short track of other lines (trivia) is not forced-only", "eng",
			[]SubtitleTrack{full, timed(english(63, 0), 33*time.Second+2*time.Second, 90*time.Second)},
			0, 0, "--all-subtitles"},
		{"English film, no foreign parts", "eng",
			[]SubtitleTrack{english(1257, 0), english(807, 0)}, 0, 0, "--all-subtitles"},
		{"no English subtitles", "eng", []SubtitleTrack{french}, 0, 0, "--all-subtitles"},
		{"sound descriptions are never the default", "arc",
			[]SubtitleTrack{{Language: "eng", Codec: "hdmv_pgs_subtitle",
				Captions: 639, SoundOnly: true}}, 0, 0, "--all-subtitles"},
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
	if got := strings.Join(aramaic.Args([]string{"eng"}, nil, nil), " "); !strings.Contains(got,
		"--audio-lang-list eng,arc") {
		t.Errorf("film's own audio dropped: %q", got)
	}
}

func TestTextSubtitlesTakeTheDefault(t *testing.T) {
	read := SubtitleTrack{Language: "eng", Codec: "hdmv_pgs_subtitle",
		Captions: 2131, Forced: 40, OCR: "read", Text: "all",
		ForcedText: "forced"}
	other := SubtitleTrack{Language: "fra", Codec: "hdmv_pgs_subtitle"}
	settings := Settings{}
	chooseSubtitles(&Analysis{AudioLanguage: "eng",
		Subtitles: []SubtitleTrack{read, other}}, &settings)
	if settings.SubtitleForcedFrom != 0 || settings.TextDefault != 2 ||
		len(settings.TextSubtitles) != 2 || !settings.TextSubtitles[1].Forced {
		t.Fatalf("forced text track not the default: %+v", settings)
	}
	got := strings.Join(settings.Args(nil, nil, []string{"a.ass", "b.ass"}), " ")
	if !strings.Contains(got, "--all-subtitles --ssa-file a.ass,b.ass "+
		"--ssa-lang eng,eng --ssa-default=2") {
		t.Errorf("args %q", got)
	}

	foreign := Settings{}
	read.Forced, read.ForcedText = 0, ""
	chooseSubtitles(&Analysis{AudioLanguage: "arc",
		Subtitles: []SubtitleTrack{read}}, &foreign)
	if foreign.SubtitleDefault != 0 || foreign.TextDefault != 1 {
		t.Errorf("full text track not the default: %+v", foreign)
	}
	if got := strings.Join(foreign.Args(nil, nil, nil), " "); strings.Contains(got, "--ssa") {
		t.Errorf("text tracks added without files: %q", got)
	}
}

func TestSubtitleNames(t *testing.T) {
	s := Settings{SubtitleTracks: []string{"eng", "spa", "eng"},
		SubtitleCodecs:     []string{"hdmv_pgs_subtitle", "hdmv_pgs_subtitle", "subrip"},
		SubtitleForcedFrom: 1,
		TextSubtitles: []TextSubtitle{{Source: 1, Language: "eng"},
			{Source: 1, Language: "eng", Forced: true}}}
	got := strings.Join(s.nameArgs(nil, true), " ")
	want := "--subname English (picture),Spanish (picture),English 2 (text)," +
		"English forced (picture),English (text),English forced (text)"
	if got != want {
		t.Errorf("names = %q, want %q", got, want)
	}
	// A language list drops the Spanish track from the names too.
	got = strings.Join(s.nameArgs([]string{"eng"}, false), " ")
	if want := "--subname English (picture),English 2 (text),English forced (picture)"; got != want {
		t.Errorf("names = %q, want %q", got, want)
	}
	if got := trackName("arc", 1, true, false); got != "Aramaic (picture)" {
		t.Errorf("Aramaic = %q", got)
	}
	// Nightmare Before Christmas: two English picture tracks, each read.
	two := Settings{SubtitleTracks: []string{"eng", "spa", "eng"},
		SubtitleCodecs: []string{"hdmv_pgs_subtitle", "hdmv_pgs_subtitle", "hdmv_pgs_subtitle"},
		TextSubtitles: []TextSubtitle{{Source: 1, Language: "eng"},
			{Source: 3, Language: "eng"}}}
	got = strings.Join(two.nameArgs(nil, true), " ")
	if want := "--subname English (picture),Spanish (picture),English 2 (picture)," +
		"English (text),English 2 (text)"; got != want {
		t.Errorf("names = %q, want %q", got, want)
	}
	// Settings from before the codecs were kept name nothing.
	if args := (Settings{SubtitleTracks: []string{"eng"}}).nameArgs(nil, false); args != nil {
		t.Errorf("old settings named %q", args)
	}
}
