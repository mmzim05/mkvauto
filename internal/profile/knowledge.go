package profile

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// The ledger of what is known about tuning the encoder (#107): one finding
// for each parameter value that was measured to cause bad behaviour (soft
// picture, lost grain, banding, a size blow-up) or to hold. The tuning loop
// treats a bad finding for the film's category as a hard constraint, and a
// default in code that lands on one fails a test, so a setting known to be
// bad is not changed back into by accident.

//go:embed knowledge.json
var knowledgeData []byte

// Finding is one entry of the ledger.
type Finding struct {
	ID string `json:"id"`
	// Parameter is what was tuned: crf, film_grain, denoise, variance_boost,
	// preset, aq_mode, tune or encoder. A numeric parameter has a range
	// (From to To, both inclusive), a named one a Text value.
	Parameter string  `json:"parameter"`
	From      float64 `json:"from,omitempty"`
	To        float64 `json:"to,omitempty"`
	Text      string  `json:"text,omitempty"`
	// Encoder the finding is about ("" for any); Category the kind of film
	// it applies to ("" for any): animation, live action, heavy grain,
	// dark, UHD, HD.
	Encoder  string `json:"encoder,omitempty"`
	Category string `json:"category,omitempty"`
	// Scope is "category" (the default: a constraint for every film of the
	// category) or "film" (evidence about one film, Film, that the floors
	// judge for the others).
	Scope string `json:"scope,omitempty"`
	Film  string `json:"film,omitempty"`
	// Verdict is "bad" (it causes Problem) or "good" (known to hold).
	Verdict  string `json:"verdict"`
	Problem  string `json:"problem,omitempty"`
	Evidence string `json:"evidence"`
	Date     string `json:"date"`
	Issue    string `json:"issue"`
	Commit   string `json:"commit"`
}

// Knowledge is the whole ledger.
type Knowledge struct {
	Version  int       `json:"version"`
	Findings []Finding `json:"findings"`
}

var (
	ledgerOnce sync.Once
	ledger     *Knowledge
	ledgerErr  error
)

// Ledger is the embedded ledger; a broken one is an error the tests catch.
func Ledger() (*Knowledge, error) {
	ledgerOnce.Do(func() {
		ledger, ledgerErr = ParseKnowledge(knowledgeData)
	})
	return ledger, ledgerErr
}

// ParseKnowledge reads and checks a ledger.
func ParseKnowledge(data []byte) (*Knowledge, error) {
	var k Knowledge
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, fmt.Errorf("read the knowledge ledger: %w", err)
	}
	if k.Version != 1 {
		return nil, fmt.Errorf("the knowledge ledger is version %d, not 1", k.Version)
	}
	seen := map[string]bool{}
	for _, f := range k.Findings {
		switch {
		case f.ID == "" || seen[f.ID]:
			return nil, fmt.Errorf("finding %q has no unique id", f.ID)
		case f.Verdict != "bad" && f.Verdict != "good":
			return nil, fmt.Errorf("finding %s: verdict %q is not bad or good", f.ID, f.Verdict)
		case f.Parameter == "" || f.Evidence == "" || f.Date == "" || f.Issue == "":
			return nil, fmt.Errorf("finding %s lacks its parameter, evidence, date or issue", f.ID)
		case f.Parameter == "crf" && f.To < f.From:
			return nil, fmt.Errorf("finding %s: the range %g to %g is backwards", f.ID, f.From, f.To)
		}
		seen[f.ID] = true
	}
	return &k, nil
}

// categoriesOf are the categories a film's class names ("HD, animation,
// heavy grain"): the words of the class, plus HD or UHD from the size.
func categoriesOf(class string) []string {
	class = strings.ToLower(class)
	var found []string
	for _, c := range []string{"animation", "live action", "heavy grain", "dark", "uhd", "hd"} {
		if strings.Contains(class, c) {
			found = append(found, c)
		}
	}
	return found
}

// applies reports a finding about a film of the categories on the encoder.
func (f Finding) applies(encoder string, categories []string) bool {
	if f.Encoder != "" && !strings.EqualFold(f.Encoder, encoder) {
		return false
	}
	if f.Category == "" {
		return true
	}
	for _, c := range categories {
		if c == f.Category {
			return true
		}
	}
	return false
}

// BadCRFRanges are the CRF ranges the ledger marks bad for a film of this
// class on this encoder; the loop never tries or chooses a CRF in one.
func (k *Knowledge) BadCRFRanges(encoder, class string) []Finding {
	categories := categoriesOf(class)
	var bad []Finding
	for _, f := range k.Findings {
		if f.Verdict == "bad" && f.Parameter == "crf" && f.Scope != "film" &&
			f.applies(encoder, categories) {
			bad = append(bad, f)
		}
	}
	return bad
}

// BadValue is the bad finding for a named value (a preset, a tune, an
// encoder) on this encoder for a film of this class, nil when none.
func (k *Knowledge) BadValue(parameter, text, encoder, class string) *Finding {
	categories := categoriesOf(class)
	for i, f := range k.Findings {
		if f.Verdict == "bad" && f.Parameter == parameter && f.Scope != "film" &&
			strings.EqualFold(f.Text, text) && f.applies(encoder, categories) {
			return &k.Findings[i]
		}
	}
	return nil
}

// constrain narrows a CRF search by the ledger's bad ranges: the highest CRF
// stops below the lowest bad range above the start, the lowest above the
// highest bad range below it. A bad range around the start itself moves
// the start out of it. It returns the findings that shaped the search.
func (k *Knowledge) constrain(plan *loop, encoder, class string) []Finding {
	var used []Finding
	for _, f := range k.BadCRFRanges(encoder, class) {
		switch {
		case f.From > plan.Start && f.From-1 < plan.Highest:
			plan.Highest = f.From - 1
		case f.To < plan.Start && f.To+1 > plan.Lowest:
			plan.Lowest = f.To + 1
		case f.From <= plan.Start && plan.Start <= f.To:
			// The start is itself in a bad range: begin on its better side
			// (the side with room, else below).
			if f.To+1 <= plan.Highest {
				plan.Start, plan.Lowest = f.To+1, max(plan.Lowest, f.To+1)
			} else {
				plan.Start, plan.Highest = f.From-1, min(plan.Highest, f.From-1)
			}
		default:
			continue
		}
		used = append(used, f)
	}
	return used
}

// candidateFile is where findings of a tuning run that need review are
// appended (JSON lines); empty keeps them out.
var (
	candidateMu   sync.Mutex
	candidateFile string
)

// SetCandidatesFile says where RecordCandidate appends.
func SetCandidatesFile(path string) {
	candidateMu.Lock()
	candidateFile = path
	candidateMu.Unlock()
}

// RecordCandidate appends a finding that is a candidate for the ledger: a
// trial that failed a floor. It becomes a ledger entry only through
// review (docs/tuning-history.md), never by itself.
func RecordCandidate(f Finding) error {
	candidateMu.Lock()
	defer candidateMu.Unlock()
	if candidateFile == "" {
		return nil
	}
	file, err := os.OpenFile(candidateFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = file.Write(append(data, '\n'))
	return err
}
