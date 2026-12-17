package logs

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestTheJournalKeepsWarningsAndErrorsAcrossAFileRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.log")
	journal := NewJournal(path, 300)
	if err := journal.Append(Infof("", "not kept")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := journal.Append(Errorf("encode:a", "failure number %d with some padding text", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := journal.Append(Warnf("/dev/sr0", "slow drive")); err != nil {
		t.Fatal(err)
	}
	last := journal.Last(3)
	if len(last) != 3 || last[2].Message != "slow drive" || last[2].Level != Warn ||
		last[0].Message != "failure number 8 with some padding text" {
		t.Fatalf("last entries %+v", last)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("the journal did not rotate: %v", err)
	}
	for _, entry := range journal.Last(100) {
		if entry.Message == "not kept" {
			t.Error("an info entry was kept")
		}
	}
}

func TestAJournalWithoutAPathKeepsNothingAndFailsNever(t *testing.T) {
	journal := NewJournal("", 100)
	if err := journal.Append(Errorf("", "x")); err != nil || len(journal.Last(5)) != 0 {
		t.Fatalf("journal with no path: %v, %v", err, journal.Last(5))
	}
}
