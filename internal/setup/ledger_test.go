package setup

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/mmzim/mkvauto/internal/profile"
)

// TestNoRecommendedPresetLandsOnABadFinding keeps a preset of
// internal/setup/recommended from using a CRF the knowledge ledger marks
// bad for every film (a finding with no category).
func TestNoRecommendedPresetLandsOnABadFinding(t *testing.T) {
	k, err := profile.Ledger()
	if err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(recommendedPresets, "recommended/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("presets %v, %v", files, err)
	}
	for _, name := range files {
		data, _ := recommendedPresets.ReadFile(name)
		var file struct {
			PresetList []struct {
				PresetName         string
				VideoEncoder       string
				VideoQualitySlider float64
				VideoPreset        string
			}
		}
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		for _, p := range file.PresetList {
			for _, f := range k.BadCRFRanges(p.VideoEncoder, "") {
				if f.Category == "" && p.VideoQualitySlider >= f.From && p.VideoQualitySlider <= f.To {
					t.Errorf("%s: CRF %g is in the bad range %g-%g (%s)", p.PresetName,
						p.VideoQualitySlider, f.From, f.To, f.ID)
				}
			}
			if f := k.BadValue("preset", p.VideoPreset, p.VideoEncoder, ""); f != nil {
				t.Errorf("%s: preset %s is bad (%s)", p.PresetName, p.VideoPreset, f.ID)
			}
		}
	}
}
