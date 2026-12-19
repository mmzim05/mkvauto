package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmzim/mkvauto/internal/disk"
)

func TestTheEmbeddedLedgerParsesAndEveryFindingSaysWhere(t *testing.T) {
	k, err := Ledger()
	if err != nil || len(k.Findings) < 5 {
		t.Fatalf("ledger = %v, %v", k, err)
	}
	for _, f := range k.Findings {
		if f.Date == "" || f.Evidence == "" || f.Issue == "" || !strings.HasPrefix(f.Issue, "#") {
			t.Errorf("finding %s lacks its evidence, date or issue: %+v", f.ID, f)
		}
	}
}

func TestALedgerWithAMissingFieldOrABadVerdictIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"verdict":   `{"version":1,"findings":[{"id":"a","parameter":"crf","verdict":"maybe","evidence":"e","date":"d","issue":"#1"}]}`,
		"evidence":  `{"version":1,"findings":[{"id":"a","parameter":"crf","verdict":"bad","date":"d","issue":"#1"}]}`,
		"duplicate": `{"version":1,"findings":[{"id":"a","parameter":"tune","verdict":"bad","evidence":"e","date":"d","issue":"#1"},{"id":"a","parameter":"tune","verdict":"bad","evidence":"e","date":"d","issue":"#1"}]}`,
		"backwards": `{"version":1,"findings":[{"id":"a","parameter":"crf","from":9,"to":3,"verdict":"bad","evidence":"e","date":"d","issue":"#1"}]}`,
		"version":   `{"version":2,"findings":[]}`,
	} {
		if _, err := ParseKnowledge([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func testLedger() *Knowledge {
	return &Knowledge{Version: 1, Findings: []Finding{
		{ID: "high", Parameter: "crf", From: 26, To: 63, Category: "heavy grain", Verdict: "bad", Problem: "soft"},
		{ID: "low", Parameter: "crf", From: 0, To: 11, Category: "heavy grain", Verdict: "bad", Problem: "huge"},
		{ID: "film", Parameter: "crf", From: 20, To: 63, Category: "heavy grain", Scope: "film", Film: "X", Verdict: "bad"},
		{ID: "other", Parameter: "crf", From: 22, To: 63, Category: "animation", Verdict: "bad"},
		{ID: "good", Parameter: "crf", From: 23, To: 31, Category: "heavy grain", Verdict: "good"},
	}}
}

func TestTheLoopNeverReachesACRFTheLedgerCallsBadForTheFilmsClass(t *testing.T) {
	plan := loop{Start: 23, Lowest: 15, Highest: 31}
	used := testLedger().constrain(&plan, "svt_av1_10bit", "HD, live action, heavy grain")
	if plan.Highest != 25 || plan.Lowest != 15 {
		t.Fatalf("bounds %g to %g; want the top cut to 25 and the bottom (above the bad 0-11) kept", plan.Lowest, plan.Highest)
	}
	if len(used) != 1 || used[0].ID != "high" {
		t.Fatalf("findings used = %+v; want only the high band (the film-scoped and other-category ones do not constrain)", used)
	}
	// A start inside a bad band moves out of it; a bad band below raises the floor.
	plan = loop{Start: 8, Lowest: 4, Highest: 16}
	testLedger().constrain(&plan, "svt_av1_10bit", "HD, heavy grain")
	if plan.Start != 12 || plan.Lowest != 12 {
		t.Fatalf("start %g lowest %g; want both 12, just out of the bad 0 to 11", plan.Start, plan.Lowest)
	}
	// A class the findings are not about is left alone.
	plan = loop{Start: 23, Lowest: 15, Highest: 31}
	if used := testLedger().constrain(&plan, "svt_av1_10bit", "HD, live action"); len(used) != 0 || plan.Highest != 31 {
		t.Fatalf("a film outside the category was constrained: %+v %+v", plan, used)
	}
}

func TestANamedValueTheLedgerCallsBadIsFound(t *testing.T) {
	k, _ := Ledger()
	if f := k.BadValue("tune", "grain", "x265", "HD, live action"); f == nil {
		t.Error("x265 tune=grain is not found bad")
	}
	if f := k.BadValue("tune", "grain", "svt_av1_10bit", "HD"); f != nil {
		t.Errorf("tune=grain was called bad for SVT-AV1: %+v", f)
	}
}

func TestNoDefaultOfTheSelectorLandsOnABadFinding(t *testing.T) {
	k, err := Ledger()
	if err != nil {
		t.Fatal(err)
	}
	for _, discType := range []disk.DiscType{disk.DiscTypeBluRay, disk.DiscTypeDVD, disk.DiscTypeUHD4K} {
		for _, grain := range []string{GrainNone, GrainLight, GrainMedium, GrainHeavy} {
			for _, animated := range []bool{false, true} {
				a := Typical(discType)
				a.GrainLevel, a.Animated = grain, animated
				s := Select(a)
				for _, f := range k.BadCRFRanges(s.Encoder, s.Class) {
					if s.Quality >= f.From && s.Quality <= f.To {
						t.Errorf("%v %v animated=%v: base CRF %g is in the bad range %g-%g of %s (%s)",
							discType, grain, animated, s.Quality, f.From, f.To, f.ID, s.Class)
					}
				}
			}
		}
	}
}

func TestATrialThatFailedAFloorIsRecordedAsACandidateNotAFinding(t *testing.T) {
	file := filepath.Join(t.TempDir(), "candidates.jsonl")
	SetCandidatesFile(file)
	defer SetCandidatesFile("")
	trial := &detailTrial{thresholds: DefaultThresholds(),
		scores: map[float64]Measures{29: {Detail: 0.05, VMAF: 97, Low: 95, SourceCambi: 0.5}}}
	settings := &Settings{Encoder: "svt_av1_10bit", Class: "HD, live action, heavy grain"}
	trial.noteFailures(settings, []Trial{{X: 23, Loss: 0.5}, {X: 29, Loss: 2.5}})
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"parameter":"crf"`, `"from":29`, `"verdict":"bad"`, "detail loss over its limit", `"category":"live action"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("candidate %s lacks %s", data, want)
		}
	}
	if k, _ := Ledger(); len(k.Findings) > 0 {
		for _, f := range k.Findings {
			if strings.HasPrefix(f.ID, "candidate-") {
				t.Errorf("a candidate reached the ledger: %s", f.ID)
			}
		}
	}
	trial.noteFailures(settings, []Trial{{X: 23, Loss: 0.5}}) // no failure: nothing more
	if after, _ := os.ReadFile(file); string(after) != string(data) {
		t.Error("a run with no failed trial added a candidate")
	}
}

func TestEveryFindingHasAnEntryInTheHistory(t *testing.T) {
	history, err := os.ReadFile("../../docs/tuning-history.md")
	if err != nil {
		t.Fatal(err)
	}
	k, err := Ledger()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range k.Findings {
		if !strings.Contains(string(history), "`"+f.ID+"`") {
			t.Errorf("finding %s is not named in docs/tuning-history.md", f.ID)
		}
		if !strings.Contains(string(history), f.Issue) {
			t.Errorf("finding %s: no history entry mentions its issue %s", f.ID, f.Issue)
		}
	}
}
