package profile

import "testing"

func TestXPSNRIsReadFromFfmpegsSummaryLine(t *testing.T) {
	log := "[Parsed_xpsnr_2 @ 0x1] XPSNR  y: 40.5000  u: 46.0000  v: 44.0000  (minimum: 38.2)\nframe=72\n"
	got, err := parseXPSNR(log)
	if err != nil || got < 41.99 || got > 42.01 {
		t.Errorf("got %v, %v; want (4*40.5+46+44)/6 = 42", got, err)
	}
	// An identical picture is infinite: it counts as the cap, not as NaN.
	got, err = parseXPSNR("XPSNR  y: inf  u: inf  v: inf  (minimum: inf)")
	if err != nil || got != xpsnrCap {
		t.Errorf("identical: got %v, %v; want %v", got, err, xpsnrCap)
	}
	if _, err := parseXPSNR("nothing here"); err == nil {
		t.Error("a log with no XPSNR line must be an error")
	}
}
