package rescue

import "testing"

func TestFindDamageGroupsNeighbouringZeroUnits(t *testing.T) {
	path := numberedStream(t, 12, 3, 4, 9)
	got, err := FindDamage(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Range{{Start: 18432, End: 30720}, {Start: 55296, End: 61440}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("damage %v; want %v", got, want)
	}
}

func TestFindDamageOfACleanStreamIsEmpty(t *testing.T) {
	got, err := FindDamage(numberedStream(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("damage %v; want none", got)
	}
}

func TestFindDamageSeesAHoleAtTheEnd(t *testing.T) {
	got, err := FindDamage(numberedStream(t, 5, 4))
	if err != nil {
		t.Fatal(err)
	}
	want := Range{Start: 24576, End: 30720}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("damage %v; want [%v]", got, want)
	}
}
