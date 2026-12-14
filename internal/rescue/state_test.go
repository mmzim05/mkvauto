package rescue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResultSurvivesTheRoundTripThroughItsFile(t *testing.T) {
	dir := t.TempDir()
	want := &Result{Joined: "/film.mkv", Gaps: GapReport{Lost: 55,
		Gaps: []Gap{{DiscAt: 100, JoinedAt: 90, Lost: 5}}},
		Warnings: []string{"one"}}
	if err := SaveResult(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadResult(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Joined != "/film.mkv" || got.Gaps.Lost != 55 || got.Gaps.Gaps[0].JoinedAt != 90 ||
		got.Warnings[0] != "one" {
		t.Fatalf("result %+v; want what was saved", got)
	}
}

func TestPlanAndProgressSurviveTheirFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := SavePlan(path, Plan{Device: "/dev/sr1", Title: 4, Adaptive: true}); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadPlan(path)
	if err != nil || plan.Device != "/dev/sr1" || plan.Title != 4 || !plan.Adaptive {
		t.Fatalf("plan %+v, error %v; want the saved plan", plan, err)
	}
	progress := filepath.Join(t.TempDir(), "progress.json")
	if err := SaveProgress(progress, Progress{Phase: PhaseRip, Fraction: 0.5}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProgress(progress)
	if err != nil || got.Phase != PhaseRip || got.Fraction != 0.5 {
		t.Fatalf("progress %+v, error %v; want the saved progress", got, err)
	}
}

func TestWriteReportsLeavesTheDataAndTheText(t *testing.T) {
	dir := t.TempDir()
	result := &Result{Gaps: GapReport{Length: 60, JoinedLength: 60}}
	if err := WriteReports(dir, result); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, ReportText))
	if err != nil || !strings.Contains(string(text), "nothing lost") {
		t.Fatalf("text %q, error %v; want the report", text, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ReportJSON)); err != nil {
		t.Fatal(err)
	}
}
