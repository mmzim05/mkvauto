package logs

import "testing"

func TestAnEntryIsALineWithItsSourceInBrackets(t *testing.T) {
	cases := []struct {
		entry Entry
		want  string
	}{
		{Infof("/dev/sr0", "ripped %d titles", 3), "[/dev/sr0] ripped 3 titles"},
		{Errorf("encode:abc", "failed: %v", "disk full"), "[encode:abc] failed: disk full"},
		{Warnf("", "no drive"), "no drive"},
	}
	for _, c := range cases {
		if got := c.entry.Line(); got != c.want {
			t.Errorf("line %q; want %q", got, c.want)
		}
	}
	if Errorf("x", "y").Level != Error || Infof("x", "y").Level != Info {
		t.Error("levels not set")
	}
}
