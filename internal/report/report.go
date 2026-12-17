// Package report builds the problem report: one Markdown file with what is
// needed to debug a failure (versions, settings, setup checks, the queue,
// the logs, the files of the movie concerned), so the user does not have to
// collect it. Secrets are removed before anything is written.
package report

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
)

const (
	// LatestName is the copy of the newest report, so "the latest report"
	// is always one known file.
	LatestName = "latest.md"
	// keep is how many reports stay in the folder.
	keep = 20
	// MaxSection cuts a section longer than this many bytes (the end is
	// kept: it is where a log's failure is).
	MaxSection = 120 << 10
)

// Section is one titled part of the report.
type Section struct {
	Title string
	Body  string
}

// Report is the collected information.
type Report struct {
	Created time.Time
	// Subject says what the report is about ("drive /dev/sr0", "movie
	// Heat (1995)"); Note is what the user wrote.
	Subject  string
	Note     string
	Sections []Section
}

// Add appends a section; an empty body is left out.
func (r *Report) Add(title, body string) {
	if strings.TrimSpace(body) == "" {
		return
	}
	r.Sections = append(r.Sections, Section{Title: title, Body: body})
}

// Markdown renders the report.
func (r Report) Markdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# mkvauto problem report\n\n- Created: %s\n",
		r.Created.Format("2006-01-02 15:04:05 MST"))
	if r.Subject != "" {
		fmt.Fprintf(&out, "- About: %s\n", r.Subject)
	}
	if strings.TrimSpace(r.Note) != "" {
		fmt.Fprintf(&out, "\n## What went wrong (the user's words)\n\n%s\n", strings.TrimSpace(r.Note))
	}
	for _, section := range r.Sections {
		fmt.Fprintf(&out, "\n## %s\n\n```\n%s\n```\n", section.Title,
			strings.TrimRight(Tail(section.Body, MaxSection), "\n"))
	}
	return out.String()
}

// Tail keeps the last max bytes of text, cut at a line start, and says so
// when it cut.
func Tail(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := text[len(text)-max:]
	if i := strings.IndexByte(cut, '\n'); i >= 0 {
		cut = cut[i+1:]
	}
	return "[earlier lines left out]\n" + cut
}

// LastLines keeps the last n lines of text.
func LastLines(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return fmt.Sprintf("[%d earlier lines left out]\n%s",
		len(lines)-n, strings.Join(lines[len(lines)-n:], "\n"))
}

// secretPatterns are secrets that show up in text by their shape.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(authorization:\s*bearer\s+)\S+`),
	regexp.MustCompile(`(?i)((?:api[_-]?key|token|password|passwd|secret)["']?\s*[:=]\s*["']?)[^\s"',}]+`),
	regexp.MustCompile(`https://discord(?:app)?\.com/api/webhooks/\S+`),
	regexp.MustCompile(`(?i)(://[^/\s:@]+:)[^@\s/]+(@)`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`),
}

// Redact blanks the secrets in text: the exact values in secrets, and
// anything shaped like a token, password, webhook or URL login.
func Redact(text string, secrets []string) string {
	// Longest first, so a secret holding another is blanked whole.
	sorted := append([]string(nil), secrets...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, secret := range sorted {
		if len(secret) >= 4 {
			text = strings.ReplaceAll(text, secret, "<removed>")
		}
	}
	for i, pattern := range secretPatterns {
		switch i {
		case 0, 1:
			text = pattern.ReplaceAllString(text, "${1}<removed>")
		case 3:
			text = pattern.ReplaceAllString(text, "${1}<removed>${2}")
		default:
			text = pattern.ReplaceAllString(text, "<removed>")
		}
	}
	return text
}

// Saved is a written report.
type Saved struct {
	// Path is the report's file, Latest the copy that always holds the
	// newest one.
	Path   string `json:"path"`
	Latest string `json:"latest"`
	Size   int    `json:"size"`
	// Text is the report, for a copy button; empty when it is too large
	// to send to the page.
	Text string `json:"text,omitempty"`
}

// maxTextToPage is the largest report whose text goes to the page.
const maxTextToPage = 400 << 10

// Save writes the report (secrets removed) in dir as
// mkvauto-report-<time>.md and as latest.md, and removes the oldest ones
// beyond the last 20.
func Save(dir string, r Report, secrets []string) (Saved, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Saved{}, fmt.Errorf("make the reports folder: %w", err)
	}
	text := Redact(r.Markdown(), secrets)
	name := "mkvauto-report-" + r.Created.Format("20060102-150405") + ".md"
	path := filepath.Join(dir, name)
	latest := filepath.Join(dir, LatestName)
	for _, file := range []string{path, latest} {
		if err := fsutil.WriteFileAtomic(file, []byte(text), 0o600); err != nil {
			return Saved{}, fmt.Errorf("write the report: %w", err)
		}
	}
	prune(dir)
	saved := Saved{Path: path, Latest: latest, Size: len(text)}
	if len(text) <= maxTextToPage {
		saved.Text = text
	}
	return saved, nil
}

// prune removes the oldest reports beyond keep.
func prune(dir string) {
	files, err := filepath.Glob(filepath.Join(dir, "mkvauto-report-*.md"))
	if err != nil || len(files) <= keep {
		return
	}
	sort.Strings(files) // the time in the name sorts oldest first
	for _, file := range files[:len(files)-keep] {
		os.Remove(file)
	}
}
