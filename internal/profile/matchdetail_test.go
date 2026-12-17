package profile

import (
	"strings"
	"testing"
)

func TestDetailReasonSaysWhichWayTheQualityWent(t *testing.T) {
	cases := []struct {
		name                        string
		start, quality, first, curr float64
		want                        string
	}{
		{"within the limit", 26, 26, 0.013, 0.013, "CRF 26 loses 1% of the detail"},
		{"no gain", 26, 26, 0.05, 0.05, "but a lower CRF gains under 8% of that: kept"},
		{"lowered", 26, 22, 0.05, 0.015, "CRF 26 lost 5% of the detail"},
	}
	for _, c := range cases {
		got := detailReason(c.start, c.quality, c.first, c.curr, 4)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q; want it to contain %q", c.name, got, c.want)
		}
	}
}
