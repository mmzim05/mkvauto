package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSecretsAreRemovedByValueAndByShape(t *testing.T) {
	text := strings.Join([]string{
		"tmdb key abcd1234efgh5678",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.c2lnbmF0dXJl",
		`password: "hunter22"`,
		"api_key=SECRETVALUE99",
		"hook https://discord.com/api/webhooks/123/abcDEF",
		"mount smb://mike:pw0rd@nas/movies",
		"worker joined with code 3BZDGJUFYL",
	}, "\n")
	got := Redact(text, []string{"abcd1234efgh5678"})
	for _, leaked := range []string{"abcd1234efgh5678", "eyJhbGci", "hunter22",
		"SECRETVALUE99", "abcDEF", "pw0rd"} {
		if strings.Contains(got, leaked) {
			t.Errorf("%q is still in the report:\n%s", leaked, got)
		}
	}
	if !strings.Contains(got, "smb://mike:<removed>@nas/movies") ||
		!strings.Contains(got, "worker joined") {
		t.Errorf("redaction removed too much:\n%s", got)
	}
}

func TestAShortSecretIsNotBlankedEverywhere(t *testing.T) {
	if got := Redact("the key is a and a", []string{"a"}); got != "the key is a and a" {
		t.Errorf("a one-letter secret changed the text: %q", got)
	}
}

func TestLongSectionsKeepTheirEndAndSaySo(t *testing.T) {
	var lines []string
	for i := 0; i < 5000; i++ {
		lines = append(lines, "line "+strings.Repeat("x", 50))
	}
	lines = append(lines, "THE FAILURE")
	got := Tail(strings.Join(lines, "\n"), 1000)
	if !strings.HasSuffix(got, "THE FAILURE") || !strings.HasPrefix(got, "[earlier lines left out]") {
		t.Fatalf("tail %q", got[:60])
	}
	if got := LastLines("a\nb\nc\nd", 2); got != "[2 earlier lines left out]\nc\nd" {
		t.Errorf("last lines %q", got)
	}
}

func TestMarkdownHasTheNoteTheSubjectAndTheSections(t *testing.T) {
	r := Report{Created: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC),
		Subject: "movie Heat (1995)", Note: "the encode is green"}
	r.Add("Queue", "item a failed")
	r.Add("Empty", "  \n")
	md := r.Markdown()
	for _, want := range []string{"About: movie Heat (1995)", "the encode is green", "## Queue", "item a failed"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "## Empty") {
		t.Error("an empty section was written")
	}
}

func TestSaveWritesTheReportAndLatestAndKeepsTheNewestTwenty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reports")
	start := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var last Saved
	for i := 0; i < 25; i++ {
		r := Report{Created: start.Add(time.Duration(i) * time.Second), Note: "n"}
		r.Add("Config", "tmdb key SECRET1234")
		var err error
		if last, err = Save(dir, r, []string{"SECRET1234"}); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "mkvauto-report-*.md"))
	if len(files) != 20 {
		t.Fatalf("%d reports kept; want 20", len(files))
	}
	latest, err := os.ReadFile(last.Latest)
	if err != nil || strings.Contains(string(latest), "SECRET1234") {
		t.Fatalf("latest %v, secret present: %v", err, strings.Contains(string(latest), "SECRET1234"))
	}
	if last.Text == "" || !strings.HasSuffix(last.Path, "20261217-120024.md") {
		t.Errorf("saved %+v", last)
	}
	if info, _ := os.Stat(last.Path); info.Mode().Perm() != 0o600 {
		t.Errorf("report mode %v; want 0600", info.Mode().Perm())
	}
}
