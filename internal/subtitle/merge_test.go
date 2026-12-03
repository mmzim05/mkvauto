package subtitle

import "testing"

func TestMergeReadings(t *testing.T) {
	cases := []struct{ tesseract, ppocr, want string }{
		{"| got two guys", "I got two guys", "I got two guys"},
		// Nightmare Before Christmas: both engines read the I as |.
		{"| am the who", "| am the who", "I am the who"},
		{"|'m here", "", "I'm here"},
		{"a|b", "a|b", "a|b"},
		{"(SPEAKING NAVI)", "(SPEAKING NA'VI)", "(SPEAKING NA'VI)"},
		{"They are very hard to Kill.", "They are very hard to kill.",
			"They are very hard to kill."},
		{"-(CHUCKLEYS)", "-(CHUCKLES)", "-(CHUCKLES)"},
		{"Uh, link...", "Uh, link..", "Uh, link..."},
		{"That's it.", "That's it", "That's it."},
		{"-No! Please!", "-No!Please!", "-No! Please!"},
		{"MAN: Yeah! Yeah!", "MAN:Yeah!Yeah!", "MAN: Yeah! Yeah!"},
		{"QUARITCH: Freeze itrightthere.", "QUARITCH: Freeze it right there.",
			"QUARITCH: Freeze it right there."},
		{"", "Hello.", "Hello."},
		{"Hello.", "", "Hello."},
	}
	for _, c := range cases {
		if got := mergeReadings(c.tesseract, c.ppocr); got != c.want {
			t.Errorf("mergeReadings(%q, %q) = %q, want %q",
				c.tesseract, c.ppocr, got, c.want)
		}
	}
}

func TestTesseractWordsKeepQuotes(t *testing.T) {
	tsv := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
		"5\t1\t1\t1\t1\t1\t0\t0\t10\t10\t95.1\t-\"Jarhead\n" +
		"5\t1\t1\t1\t1\t2\t20\t0\t10\t10\t94.6\tclan?\"\n"
	if got, want := tesseractWords([]byte(tsv)), `-"Jarhead clan?"`; got != want {
		t.Errorf("tesseractWords = %q, want %q", got, want)
	}
}
