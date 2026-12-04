package app

import "testing"

func TestFolderTitle(t *testing.T) {
	cases := map[string][2]string{
		"Alita Battle Angel (2019)":                  {"Alita Battle Angel", "2019"},
		"Avengers_ Infinity War (2018)":              {"Avengers_ Infinity War", "2018"},
		"Avatar (2009) [tmdbid-19995]":               {"Avatar", "2009"},
		"Pirates of the Caribbean_ The Curse (2003)": {"Pirates of the Caribbean_ The Curse", "2003"},
	}
	for name, want := range cases {
		m := folderTitle.FindStringSubmatch(name)
		if m == nil || m[1] != want[0] || m[2] != want[1] {
			t.Errorf("%s: got %v", name, m)
		}
	}
}
