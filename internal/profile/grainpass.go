package profile

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// SceneGrain is the grain a scene gets back (MissingGrain).
type SceneGrain struct {
	Table string  `json:"table"`
	Scale float64 `json:"scale"` // strength against the table: 1, or 0 for none
	Loss  float64 `json:"loss"`  // grainError of the luma
	// Kept is the share of the source's luma grain the encode has with the table.
	Kept   float64 `json:"kept,omitempty"`
	Reason string  `json:"reason"`
}

// SceneTable is one scene's table at its final strength, from its start.
type SceneTable struct {
	Start float64
	Table string // single entry
	Scale float64
}

// JoinGrainTables joins per-scene tables into one table for the whole
// film: each scene's entry runs from its start to the next scene's start
// (the last to the end), with its own parameters at its strength.
func JoinGrainTables(scenes []SceneTable) (string, error) {
	if len(scenes) == 0 {
		return "", errors.New("no scene tables")
	}
	// A scene without grain (empty table, strength 0) is written with the
	// parameters of its nearest neighbour that has a table, at strength 0; a
	// film where no scene has grain gets no table at all. Never apply_grain 0:
	// in HA2 every frame after such an entry decoded without grain (#132).
	scenes = append([]SceneTable(nil), scenes...)
	have := -1
	for i := range scenes {
		if scenes[i].Table != "" {
			have = i
			break
		}
	}
	if have < 0 {
		return "", nil
	}
	for i := range scenes {
		if scenes[i].Table != "" {
			have = i
			continue
		}
		scenes[i].Table, scenes[i].Scale = scenes[have].Table, 0
	}
	var out strings.Builder
	out.WriteString(grainTableHeader + "\n")
	for i, s := range scenes {
		entries, err := parseGrainTable(s.Table)
		if err != nil {
			return "", fmt.Errorf("scene %d: %w", i+1, err)
		}
		if len(entries) != 1 {
			return "", fmt.Errorf("scene %d: table has %d entries, want 1", i+1, len(entries))
		}
		end := grainTableEnd
		if i+1 < len(scenes) {
			end = strconv.FormatInt(int64(math.Round(scenes[i+1].Start*1e7)), 10)
		}
		fmt.Fprintf(&out, "E %d %s 1 %s 1\n", int64(math.Round(s.Start*1e7)), end, entries[0].seed)
		scaled := scaleGrainTable(grainTableHeader+"\nE 0 "+grainTableEnd+" 1 "+entries[0].seed+" 1\n\t"+
			strings.Join(entries[0].params, "\n\t")+"\n", max(0, s.Scale))
		for _, line := range strings.Split(strings.TrimSpace(scaled), "\n")[2:] {
			out.WriteString("\t" + strings.TrimSpace(line) + "\n")
		}
	}
	return out.String(), nil
}
