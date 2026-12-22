package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakePython(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "python")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCVVDPScoreReadsTheJODTheScriptPrints(t *testing.T) {
	c := CVVDP{Python: fakePython(t, `echo "some warning"; echo 9.25`), MaxFrames: 24}
	got, err := c.Score(context.Background(), "ref.mkv", "dist.mkv")
	if err != nil || got["cvvdp"] != 9.25 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestCVVDPScoreNamesTheScriptsErrorAndTheMissingModules(t *testing.T) {
	c := CVVDP{Python: fakePython(t, `echo "torch exploded" >&2; exit 3`)}
	if _, err := c.Score(context.Background(), "a", "b"); err == nil || !strings.Contains(err.Error(), "torch exploded") {
		t.Fatalf("%v", err)
	}
	if err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "MKVAUTO_CVVDP_PYTHON") {
		t.Fatalf("check: %v", err)
	}
}

// TestScoreRealPairs prints every metric for ref:dist pairs (MKVAUTO_TEST_PAIRS,
// comma separated), through the same scorer the tuner uses.
func TestScoreRealPairs(t *testing.T) {
	pairs := os.Getenv("MKVAUTO_TEST_PAIRS")
	if pairs == "" {
		t.Skip("MKVAUTO_TEST_PAIRS not set")
	}
	ctx := context.Background()
	score := NewScorer(ctx, func(msg string) { t.Log(msg) })
	for _, p := range strings.Split(pairs, ",") {
		rd := strings.SplitN(p, ":", 2)
		s, err := score(ctx, rd[0], rd[1])
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(s)
		t.Logf("SCORE %s %s", rd[1], b)
	}
}
