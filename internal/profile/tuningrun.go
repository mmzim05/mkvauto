package profile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mmzim/mkvauto/internal/fsutil"
	"github.com/mmzim/mkvauto/internal/tools"
)

// The tuning run (#121): phases 1 to 4 in one call, then the report. The
// heavy steps are TuneDeps functions, so the run's own logic (groups, member
// checks and splits, the parallel mode, the preset choice, the saved result)
// is tested with fakes, and the real steps are the ones built in #124 to
// #127. The final encode is RunFinal.

// TuneSettings are the choices the run takes from the app.
type TuneSettings struct {
	// Preset is "quality", "balanced" or "saver"; "" or "ask" asks the owner.
	Preset string
	// Jobs is how many groups (or scenes) the denoise search, the denoised
	// clips, the sweeps and the grain pass handle side by side (default 1).
	Jobs int
	// SweepClips is how many of a group's clips its CRF sweep encodes
	// (default 3: the leader and the next two).
	SweepClips int
	// Only limits the run to these groups (ids from the scene pass; empty:
	// all). For developing a phase on a few groups; the estimates and the
	// plans then describe the subset, not the film, so no final encode.
	Only []int
	Plan PlanOptions
	// ReportDir is the title's reports folder ("" writes no report).
	ReportDir string
	Title     string
}

// savedDenoise is one group's finished denoise search, kept so a restart
// does not search it again.
type savedDenoise struct {
	Stamp   string        `json:"stamp"`
	Leader  int           `json:"leader"`
	Members int           `json:"members"` // scenes in the group
	Choice  DenoiseChoice `json:"choice"`
	Failed  []int         `json:"failed,omitempty"`
	// Regrouped are the failed members that formed groups of their own
	// (regroupFailed); Done says the failed ones were regrouped (a search
	// saved before that is regrouped when it is read again).
	Regrouped []regrouped `json:"regrouped,omitempty"`
	Done      bool        `json:"done,omitempty"`
}

// regrouped is a group made of members that failed their group's choice:
// the leader's own search, and the members (positions among the original
// group's other scenes) that pass it.
type regrouped struct {
	Leader  int           `json:"leader"`
	Choice  DenoiseChoice `json:"choice"`
	Members []int         `json:"members,omitempty"`
}

// regroupFailed gathers the members that failed (positions in clips) into as
// few groups as it can at the same strict rule: the first of them is searched
// on its own, the others are checked against its choice, those that pass join
// it, the rest go round again. A scene for which no denoiser pays is left
// alone and the others go round again without it (they would otherwise all
// pass an empty choice and stay undenoised). Far fewer searches and sweeps than
// every failed member alone.
func regroupFailed(ctx context.Context, failed []int, clips []string, deps TuneDeps) ([]regrouped, error) {
	var out []regrouped
	rest := append([]int(nil), failed...)
	for len(rest) > 0 {
		lead := rest[0]
		choice, err := deps.Denoise(ctx, clips[lead])
		if err != nil {
			return nil, fmt.Errorf("denoise scene %s: %w", filepath.Base(clips[lead]), err)
		}
		g := regrouped{Leader: lead, Choice: choice}
		rest = rest[1:]
		if choice.Denoiser == "" || len(rest) == 0 {
			out = append(out, g)
			continue
		}
		var cl []string
		for _, i := range rest {
			cl = append(cl, clips[i])
		}
		bad, err := deps.Members(ctx, choice, cl)
		if err != nil {
			return nil, err
		}
		isBad := map[int]bool{}
		for _, b := range bad {
			isBad[b] = true
		}
		var next []int
		for k, i := range rest {
			if isBad[k] {
				next = append(next, i)
			} else {
				g.Members = append(g.Members, i)
			}
		}
		out = append(out, g)
		rest = next
	}
	return out, nil
}

// sweepTimes says where a group's sweep time went, per CRF point: the
// encoder's wall time (per second of footage) and each metric's seconds per
// clip (the "t_" scores FullScore adds).
func sweepTimes(sw GroupSweep) string {
	if len(sw.Points) == 0 {
		return "none"
	}
	n := float64(len(sw.Points))
	enc := 0.0
	sums, count := map[string]float64{}, map[string]float64{}
	for _, p := range sw.Points {
		enc += p.Seconds
		for k, v := range p.Scores {
			if strings.HasPrefix(k, "t_") {
				sums[k] += v
				count[k]++
			}
		}
	}
	keys := make([]string, 0, len(sums))
	for k := range sums {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := fmt.Sprintf("%d points, encode %.1f s per s of footage", len(sw.Points), enc/n)
	for _, k := range keys {
		out += fmt.Sprintf(", %s %.0f s", strings.TrimPrefix(k, "t_"), sums[k]/count[k])
		if count[k] < n {
			out += fmt.Sprintf(" (at %.0f)", count[k])
		}
	}
	return out
}

// filmGrain is the film's table: the scenes' tables joined.
func filmGrain(scenes []PassScene, grains map[int]SceneGrain) (string, error) {
	var tables []SceneTable
	for _, sc := range scenes {
		tables = append(tables, SceneTable{Start: sc.Start, Table: grains[sc.ID].Table, Scale: grains[sc.ID].Scale})
	}
	return JoinGrainTables(tables)
}

// grainRecordVersion changes with how a scene's grain is recorded and
// grainFitVersion with how it is fitted (3: the raw's minus the encode's, 4:
// without detail that repeats, 5: colour no coarser than the raw's,
// grainShare, #123, 6: a lower grainShare, #135): older saved ones are done
// again, the rest of the checkpoint is kept.
const (
	grainRecordVersion = 5
	grainFitVersion    = 6
)

// savedRecord and savedGrain are one scene's finished grain work.
type savedRecord struct {
	Version int         `json:"version"`
	Record  GrainRecord `json:"record"`
}

type savedGrain struct {
	Version int        `json:"version"`
	CRF     int        `json:"crf"` // the sample's
	Grain   SceneGrain `json:"grain"`
}

// sceneRecord is a scene's grain record from its checkpoint folder, made
// when it is not there.
func sceneRecord(ctx context.Context, folder string, sc PassScene, choice DenoiseChoice, deps TuneDeps) (GrainRecord, error) {
	var memo savedRecord
	saved := filepath.Join(folder, fmt.Sprintf("grain-record-%04d.json", sc.ID))
	if readJSON(saved, &memo) && memo.Version == grainRecordVersion {
		return memo.Record, nil
	}
	rec, err := deps.Record(ctx, sc, choice)
	if err != nil {
		return rec, fmt.Errorf("record the grain of scene %d: %w", sc.ID, err)
	}
	writeJSON(saved, savedRecord{Version: grainRecordVersion, Record: rec})
	return rec, nil
}

// tuneGrain is phase 4: every scene's grain, from its record and a sample
// encoded at its CRF in the balanced plan. folderOf is a scene's checkpoint
// folder.
func tuneGrain(ctx context.Context, scenes []PassScene, plans []PresetPlan, choices map[int]DenoiseChoice,
	folderOf func(scene int) string, jobs int, deps TuneDeps, step func(string)) (map[int]SceneGrain, error) {
	crf := map[int]int{}
	for _, pl := range plans {
		if pl.Name == "balanced" {
			for _, s := range pl.Scenes {
				crf[s.Scene] = s.CRF
			}
		}
	}
	grains := map[int]SceneGrain{}
	var mu sync.Mutex
	started := time.Now()
	err := forEach(ctx, len(scenes), jobs, func(ctx context.Context, i int) error {
		sc := scenes[i]
		var memo savedGrain
		saved := filepath.Join(folderOf(sc.ID), fmt.Sprintf("grain-scene-%04d.json", sc.ID))
		if !readJSON(saved, &memo) || memo.Version != grainFitVersion || memo.CRF != crf[sc.ID] {
			rec, err := sceneRecord(ctx, folderOf(sc.ID), sc, choices[sc.Group], deps)
			if err != nil {
				return err
			}
			grain, err := deps.Grain(ctx, sc, choices[sc.Group], rec, crf[sc.ID])
			if err != nil {
				return fmt.Errorf("grain of scene %d: %w", sc.ID, err)
			}
			memo = savedGrain{Version: grainFitVersion, CRF: crf[sc.ID], Grain: grain}
			writeJSON(saved, memo)
		}
		mu.Lock()
		defer mu.Unlock()
		grains[sc.ID] = memo.Grain
		if done := len(grains); done%20 == 0 || done == len(scenes) {
			per := time.Since(started) / time.Duration(done)
			step(fmt.Sprintf("Grain of scenes %d of %d, %s per scene, ends in about %s", done, len(scenes),
				timeText(per), timeText(per*time.Duration(len(scenes)-done))))
		}
		return nil
	})
	return grains, err
}

// RetuneGrain does phase 4 again for the finished tuning in dir (tuning.json)
// and saves it: the denoise, sweeps and plans stay.
func RetuneGrain(ctx context.Context, dir string, jobs int, deps TuneDeps) (*TuningResult, error) {
	res, err := LoadTuning(dir)
	if err != nil {
		return nil, err
	}
	choices, folder := map[int]DenoiseChoice{}, map[int]string{}
	for _, d := range res.Decisions {
		choices[d.Group] = d.Denoise
		folder[d.Scene] = filepath.Join(dir, filepath.Dir(filepath.Dir(d.Denoised)))
		if err := os.MkdirAll(folder[d.Scene], 0o755); err != nil {
			return nil, err
		}
	}
	step := func(s string) {
		if deps.Progress != nil {
			deps.Progress(s)
		}
	}
	step("Grain")
	grains, err := tuneGrain(ctx, res.Scenes, res.Plans, choices, func(id int) string { return folder[id] }, jobs, deps, step)
	if err != nil {
		return nil, err
	}
	for i, d := range res.Decisions {
		res.Decisions[i].Grain = grains[d.Scene]
	}
	if res.FilmGrain, err = filmGrain(res.Scenes, grains); err != nil {
		return nil, err
	}
	return res, saveTuning(dir, res)
}

func saveTuning(dir string, res *TuningResult) error {
	data, err := json.MarshalIndent(res, "", " ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, "tuning.json"), data, 0o644)
}

// runStamp names the settings and the groups with their denoise choices.
func runStamp(stamp string, groups []PassGroup, choices map[int]DenoiseChoice) string {
	h := sha256.New()
	h.Write([]byte(stamp))
	for _, g := range groups {
		c := choices[g.ID]
		fmt.Fprintf(h, "|%d:%v:%s:%g", g.ID, g.Scenes, c.Denoiser, c.Setting)
	}
	return hex.EncodeToString(h.Sum(nil))[:10]
}

// readJSON loads a saved unit; false when it is not there or not whole.
func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

// writeJSON saves a finished unit atomically; a failure only costs the
// unit being done again after a restart.
func writeJSON(path string, v any) {
	if b, err := json.Marshal(v); err == nil {
		fsutil.WriteFileAtomic(path, b, 0o644)
	}
}

// forEach runs fn for 0..n-1 with up to jobs at a time. The first error
// cancels the rest and is returned.
func forEach(ctx context.Context, n, jobs int, fn func(ctx context.Context, i int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	sem := make(chan struct{}, max(1, jobs))
	for i := 0; i < n; i++ {
		sem <- struct{}{}
		if ctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(ctx, i); err != nil {
				mu.Lock()
				if first == nil {
					first = err
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

// TuneDeps are the heavy steps of the run.
type TuneDeps struct {
	// Encoder is the preset and SVT-AV1 settings of the sweeps and the final encode.
	Encoder EncoderSetup
	// Scenes is phase 1: scenes, groups and one raw clip per scene (Clip is
	// the path relative to dir).
	Scenes func(ctx context.Context, dir string) (*ScenePass, error)
	// Denoise is phase 2 for a group's leader clip (raw, absolute path).
	Denoise func(ctx context.Context, clip string) (DenoiseChoice, error)
	// Members checks a group's choice on its other clips and returns those
	// that fail (by position in clips).
	Members func(ctx context.Context, choice DenoiseChoice, clips []string) ([]int, error)
	// Apply writes the clip denoised by choice to out (a copy when choice
	// leaves the clip alone).
	Apply func(ctx context.Context, choice DenoiseChoice, in, out string) error
	// Sweep is phase 3 for a group: its CRF sweep on the denoised clips.
	Sweep func(ctx context.Context, group int, denoised []string) (GroupSweep, error)
	// Record is phase 2's grain record of a scene: the raw's grain, and what
	// the denoise left of it.
	Record func(ctx context.Context, scene PassScene, choice DenoiseChoice) (GrainRecord, error)
	// Grain is phase 4 for a scene: the grain an encode of it at crf lacks.
	Grain func(ctx context.Context, scene PassScene, choice DenoiseChoice, rec GrainRecord, crf int) (SceneGrain, error)
	// Ask lets the owner pick a preset (settings Preset ""/"ask"); nil with
	// "ask" is an error: a silent pick would be a hidden decision.
	Ask func(ctx context.Context, plans []PresetPlan) (string, error)
	// Progress says which step runs.
	Progress func(step string)
	// Stamp names the settings and code the steps measure with. Finished
	// units kept in the work folder are reused only when it is the same, so
	// a changed setting or algorithm is never mixed with old results.
	Stamp string
}

// SceneDecision is what the run decided for one scene.
type SceneDecision struct {
	Scene    int           `json:"scene"`
	Group    int           `json:"group"`
	Denoise  DenoiseChoice `json:"denoise"`
	Grain    SceneGrain    `json:"grain"`
	Denoised string        `json:"denoised"` // clip path, relative to the work folder
}

// TuningResult is the run's output, saved as tuning.json.
type TuningResult struct {
	// Encoder is what the sweeps encoded with; the final encode uses the same.
	Encoder    EncoderSetup    `json:"encoder"`
	Title      string          `json:"title"`
	Made       time.Time       `json:"made"`
	Duration   float64         `json:"duration"`
	Scenes     []PassScene     `json:"scenes"`
	Decisions  []SceneDecision `json:"decisions"`
	Sweeps     []GroupSweep    `json:"sweeps"`
	Plans      []PresetPlan    `json:"plans"`
	Chosen     string          `json:"chosen"`
	FilmGrain  string          `json:"film_grain"` // joined table text
	ReportPath string          `json:"report_path,omitempty"`
	Notes      []string        `json:"notes,omitempty"`
}

// RunTuning runs phases 1 to 4 on the film whose work is in dir, plans the
// three presets, gets the preset and writes tuning.json (and the PDF report).
func RunTuning(ctx context.Context, dir string, set TuneSettings, deps TuneDeps) (*TuningResult, error) {
	step := func(s string) {
		if deps.Progress != nil {
			deps.Progress(s)
		}
	}
	if set.SweepClips == 0 {
		set.SweepClips = 3
	}
	step("Scenes")
	pass, err := deps.Scenes(ctx, dir)
	if err != nil {
		return nil, err
	}
	// the IDs of regrouped groups start above every scene of the film, so
	// above every group of the scene pass, the same with or without a subset
	regroupBase := 1000
	for regroupBase <= len(pass.Scenes) {
		regroupBase *= 10
	}
	if len(set.Only) > 0 {
		pass = pass.subset(set.Only)
	}
	res := &TuningResult{Encoder: deps.Encoder, Title: set.Title, Made: time.Now(), Duration: pass.Duration}
	abs := func(rel string) string { return filepath.Join(dir, rel) }
	byID := map[int]*PassScene{}
	for i := range pass.Scenes {
		byID[pass.Scenes[i].ID] = &pass.Scenes[i]
	}

	// Phase 2: per group on the leader, members checked, failures leave.
	step("Denoise")
	choices := map[int]DenoiseChoice{} // by group
	groups := append([]PassGroup(nil), pass.Groups...)
	type groupDenoise struct {
		choice    DenoiseChoice
		failed    []int // positions among the group's other scenes
		regrouped []regrouped
	}
	found := make([]groupDenoise, len(groups))
	// Each group's search is independent of the others, so Jobs of them
	// run side by side; the splits are applied below, in order.
	var mu sync.Mutex
	started := time.Now()
	finished := 0
	err = forEach(ctx, len(groups), set.Jobs, func(ctx context.Context, gi int) error {
		grp := groups[gi]
		leader := byID[grp.Scenes[0]]
		// a restart keeps the groups already searched
		saved := filepath.Join(dir, "denoise-search", fmt.Sprintf("group-%d.json", grp.ID))
		var clips []string
		for _, id := range grp.Scenes[1:] {
			clips = append(clips, abs(byID[id].Clip))
		}
		save := func() {
			m := savedDenoise{Stamp: deps.Stamp, Leader: leader.ID, Members: len(grp.Scenes), Choice: found[gi].choice,
				Failed: found[gi].failed, Regrouped: found[gi].regrouped, Done: true}
			if b, err := json.Marshal(m); err == nil {
				if os.MkdirAll(filepath.Dir(saved), 0o755) == nil {
					fsutil.WriteFileAtomic(saved, b, 0o644)
				}
			}
		}
		var memo savedDenoise
		if b, err := os.ReadFile(saved); err == nil && json.Unmarshal(b, &memo) == nil &&
			memo.Stamp == deps.Stamp && memo.Leader == leader.ID && memo.Members == len(grp.Scenes) {
			found[gi] = groupDenoise{choice: memo.Choice, failed: memo.Failed, regrouped: memo.Regrouped}
			if len(memo.Failed) > 0 && !memo.Done { // saved before the failed were regrouped
				if found[gi].regrouped, err = regroupFailed(ctx, memo.Failed, clips, deps); err != nil {
					return err
				}
				save()
			}
		} else {
			choice, err := deps.Denoise(ctx, abs(leader.Clip))
			if err != nil {
				return fmt.Errorf("denoise group %d: %w", grp.ID, err)
			}
			found[gi].choice = choice
			if len(grp.Scenes) > 1 && choice.Denoiser != "" {
				if found[gi].failed, err = deps.Members(ctx, choice, clips); err != nil {
					return fmt.Errorf("denoise members of group %d: %w", grp.ID, err)
				}
				if found[gi].regrouped, err = regroupFailed(ctx, found[gi].failed, clips, deps); err != nil {
					return fmt.Errorf("denoise group %d: %w", grp.ID, err)
				}
			}
			save()
		}
		choice := found[gi].choice
		mu.Lock()
		defer mu.Unlock()
		finished++
		per := time.Since(started) / time.Duration(finished)
		step(fmt.Sprintf("Denoise group %d done (%d of %d, scene %d): %s, %s per group, ends in about %s",
			grp.ID, finished, len(groups), grp.Scenes[0], choice.Reason, timeText(per),
			timeText(per*time.Duration(len(groups)-finished))))
		return nil
	})
	if err != nil {
		return nil, err
	}
	for gi := 0; gi < len(found); gi++ {
		grp := groups[gi]
		choice := found[gi].choice
		if len(grp.Scenes) > 1 && choice.Denoiser != "" {
			others := grp.Scenes[1:]
			keep := []int{grp.Scenes[0]}
			isFailed := map[int]bool{}
			for _, f := range found[gi].failed {
				isFailed[f] = true
			}
			for i, id := range others {
				if !isFailed[i] {
					keep = append(keep, id)
				}
			}
			// the failed members: groups of their own, made of the scenes that pass one search.
			// Their IDs come from the group they left (group 4 -> 4001, 4002 ...), so they
			// never meet a group of the scene pass, with or without a subset, and stay
			// the same when more groups are tuned (the checkpoints are found again).
			for k, rg := range found[gi].regrouped {
				ids := []int{others[rg.Leader]}
				for _, m := range rg.Members {
					ids = append(ids, others[m])
				}
				ng := PassGroup{ID: grp.ID*regroupBase + k + 1, Scenes: ids, Print: byID[ids[0]].Print}
				groups = append(groups, ng)
				choices[ng.ID] = rg.Choice
				for _, id := range ids {
					byID[id].Group = ng.ID
				}
				if len(ids) == 1 {
					res.Notes = append(res.Notes, fmt.Sprintf("scene %d left group %d (denoise did not hold) and is tuned alone", ids[0], grp.ID))
				} else {
					res.Notes = append(res.Notes, fmt.Sprintf("scenes %v left group %d (denoise did not hold) and form group %d, led by scene %d", ids, grp.ID, ng.ID, ids[0]))
				}
			}
			groups[gi].Scenes = keep
		}
		choices[groups[gi].ID] = choice
	}
	// a group's denoised clips and every later finished unit of it are kept
	// in a folder named by what they come from: the settings, the group's
	// scenes and its denoise choice, so a run over more groups (the widening,
	// #123) reuses the groups it already did
	ckOf := map[int]string{}
	denoised := map[int]string{}
	type applyJob struct{ id, group int }
	var applies []applyJob
	for _, grp := range groups {
		ck := "ckpt-" + runStamp(deps.Stamp, []PassGroup{grp}, choices)
		ckOf[grp.ID] = ck
		if err := os.MkdirAll(filepath.Join(dir, ck, "denoised"), 0o755); err != nil {
			return nil, err
		}
		for _, id := range grp.Scenes {
			applies = append(applies, applyJob{id, grp.ID})
			denoised[id] = filepath.Join(ck, "denoised", fmt.Sprintf("scene-%04d.mkv", id))
		}
	}
	step("Denoised clips")
	applied := 0
	err = forEach(ctx, len(applies), set.Jobs, func(ctx context.Context, i int) error {
		j := applies[i]
		out := abs(denoised[j.id])
		if st, err := os.Stat(out); err != nil || st.Size() == 0 { // else a restart: it is made
			part := strings.TrimSuffix(out, ".mkv") + ".part.mkv"
			if err := deps.Apply(ctx, choices[j.group], abs(byID[j.id].Clip), part); err != nil {
				os.Remove(part)
				return fmt.Errorf("denoise scene %d: %w", j.id, err)
			}
			if err := os.Rename(part, out); err != nil {
				return err
			}
		}
		mu.Lock()
		defer mu.Unlock()
		applied++
		if applied%20 == 0 || applied == len(applies) {
			step(fmt.Sprintf("Denoised clips %d of %d", applied, len(applies)))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	pass.Groups = groups
	folderOf := func(scene int) string { return filepath.Join(dir, ckOf[byID[scene].Group]) }
	step("Grain records")
	err = forEach(ctx, len(pass.Scenes), set.Jobs, func(ctx context.Context, i int) error {
		sc := pass.Scenes[i]
		_, err := sceneRecord(ctx, folderOf(sc.ID), sc, choices[sc.Group], deps)
		return err
	})
	if err != nil {
		return nil, err
	}

	// Phase 3: the sweeps.
	var sweeps []GroupSweep
	runSweeps := func(ctx context.Context) error {
		step("Encoder sweeps")
		sweeps = make([]GroupSweep, len(groups))
		done := 0
		started := time.Now()
		return forEach(ctx, len(groups), set.Jobs, func(ctx context.Context, gi int) error {
			grp := groups[gi]
			var clips []string
			for _, id := range grp.Scenes[:min(len(grp.Scenes), set.SweepClips)] {
				clips = append(clips, abs(denoised[id]))
			}
			var sw GroupSweep
			saved := filepath.Join(dir, ckOf[grp.ID], fmt.Sprintf("sweep-%d.json", grp.ID))
			if !readJSON(saved, &sw) {
				var err error
				if sw, err = deps.Sweep(ctx, grp.ID, clips); err != nil {
					return fmt.Errorf("sweep group %d: %w", grp.ID, err)
				}
				writeJSON(saved, sw)
			}
			sweeps[gi] = sw
			mu.Lock()
			defer mu.Unlock()
			done++
			per := time.Since(started) / time.Duration(done)
			step(fmt.Sprintf("Encoder sweeps group %d done (%d of %d), %s per group, ends in about %s; per point: %s",
				grp.ID, done, len(groups), timeText(per), timeText(per*time.Duration(len(groups)-done)), sweepTimes(sw)))
			return nil
		})
	}
	if err := runSweeps(ctx); err != nil {
		return nil, err
	}

	// Presets.
	step("Presets")
	plans, err := PlanPresets(pass.Scenes, sweeps, set.Plan)
	if err != nil {
		return nil, err
	}
	res.Plans = plans
	missing := map[string]bool{}
	var missingOrder []string
	for _, pl := range plans {
		for _, r := range pl.GroupReasons {
			// "group 3: metric left out: cvvdp: 0 sweep points, ..." is one fact for the film
			if i := strings.Index(r, "metric left out: "); i >= 0 {
				name := strings.SplitN(r[i+len("metric left out: "):], ":", 2)[0]
				if !missing[name] {
					missing[name] = true
					missingOrder = append(missingOrder, name)
				}
				continue
			}
			if len(res.Notes) < 200 {
				res.Notes = append(res.Notes, pl.Name+": "+r)
			}
		}
		if pl.Warning != "" {
			res.Notes = append(res.Notes, pl.Name+": WARNING: "+pl.Warning)
		}
	}
	if len(missingOrder) > 0 {
		res.Notes = append(res.Notes, "WARNING: not scored, so not in the CRF choice: "+strings.Join(missingOrder, ", "))
	}
	chosen, ask, err := PickPreset(plans, set.Preset)
	if err != nil {
		return nil, err
	}
	if ask {
		if deps.Ask == nil {
			return nil, errors.New("the preset is set to ask, but nothing can ask the owner")
		}
		name, err := deps.Ask(ctx, plans)
		if err != nil {
			return nil, fmt.Errorf("ask for the preset: %w", err)
		}
		if chosen, _, err = PickPreset(plans, name); err != nil {
			return nil, err
		}
	}
	res.Chosen = chosen.Name

	// Phase 4: the grain each scene's encode lacks, then the film's table.
	step("Grain")
	grains, err := tuneGrain(ctx, pass.Scenes, plans, choices, folderOf, set.Jobs, deps, step)
	if err != nil {
		return nil, err
	}
	if res.FilmGrain, err = filmGrain(pass.Scenes, grains); err != nil {
		return nil, err
	}

	for _, sc := range pass.Scenes {
		res.Decisions = append(res.Decisions, SceneDecision{Scene: sc.ID, Group: sc.Group,
			Denoise: choices[sc.Group], Grain: grains[sc.ID], Denoised: denoised[sc.ID]})
	}
	res.Scenes, res.Sweeps = pass.Scenes, sweeps
	if set.ReportDir != "" {
		step("Report")
		rep := TuningReport{Title: set.Title, Date: res.Made, Sweeps: sweeps, Metrics: metricsOrDefault(set.Plan),
			Plans: plans, Chosen: res.Chosen, Ideal: idealOrDefault(set.Plan), Notes: res.Notes,
			Seconds: groupSeconds(pass), Denoise: map[int][]DenoiseSeries{}}
		for g, c := range choices {
			rep.Denoise[g] = c.Series
		}
		if res.ReportPath, err = WriteReport(set.ReportDir, rep); err != nil {
			return nil, fmt.Errorf("write the report: %w", err)
		}
	}
	if err := saveTuning(dir, res); err != nil {
		return nil, err
	}
	return res, nil
}

func metricsOrDefault(o PlanOptions) []Metric {
	if o.Metrics != nil {
		return o.Metrics
	}
	return DefaultMetrics
}

func idealOrDefault(o PlanOptions) time.Duration {
	if o.Ideal != 0 {
		return o.Ideal
	}
	return 6 * time.Hour
}

func groupSeconds(p *ScenePass) map[int]float64 {
	m := map[int]float64{}
	for _, s := range p.Scenes {
		m[s.Group] += s.End - s.Start
	}
	return m
}

// FinalDeps are the parts of the final encode a caller can replace.
type FinalDeps struct {
	Encode   EncoderCommand // nil: SvtAv1App("", res.Encoder.Preset, res.Encoder.Extra)
	Grav1    string         // grav1synth ("" : the one found by tools)
	Parallel int
	Progress func(done, total int)
	// CheckSpots are the stretches (seconds) the end-to-end check measures.
	CheckSpots []float64
	Score      ScoreFunc
	// Note gets what the encode changed from the plan (nil: not told).
	Note func(string)
}

// FinalResult is what the final encode made.
type FinalResult struct {
	Output string
	Checks []SpotCheck
}

// RunFinal encodes the film from tuning.json's chosen preset: chunks per
// scene with the scene's denoise filter, joined with the film's other
// streams, the film grain written in, then the end-to-end check. fps and
// frames are the source's. denoisers resolves a choice to its filter.
func RunFinal(ctx context.Context, src, dir, out string, fps float64, frames int,
	res *TuningResult, denoisers []Denoiser, fd FinalDeps) (*FinalResult, error) {
	explicit := denoisers != nil
	if !explicit {
		denoisers = AllDenoisers()
	}
	var plan *PresetPlan
	for i := range res.Plans {
		if res.Plans[i].Name == res.Chosen {
			plan = &res.Plans[i]
		}
	}
	if plan == nil {
		return nil, fmt.Errorf("the chosen preset %q is not in the plans", res.Chosen)
	}
	crf := map[int]int{}
	for _, s := range plan.Scenes {
		crf[s.Scene] = s.CRF
	}
	// Without a GPU, a scene the Vulkan nlmeans was chosen for gets the CPU
	// nlmeans at the same setting: not the same output (smaller patch and
	// search), but the owner took it over the Vulkan software driver, which
	// makes 0.35 frames a second against about 9 (#123).
	cpuFor := map[string]string{}
	if !explicit {
		for _, d := range res.Decisions {
			if d.Denoise.Denoiser != VulkanDenoiser.Name {
				continue
			}
			if ok, why := GPUDenoise(ctx); !ok {
				cpuFor[VulkanDenoiser.Name] = DefaultDenoisers[1].Name
				if fd.Note != nil {
					fd.Note("no GPU nlmeans on this machine (" + why + "): its scenes get the CPU nlmeans at the same setting")
				}
			}
			break
		}
	}
	filters := map[int]string{}
	for _, d := range res.Decisions {
		if d.Denoise.Denoiser == "" {
			continue
		}
		name := d.Denoise.Denoiser
		if c, ok := cpuFor[name]; ok {
			name = c
		}
		found := false
		for _, dn := range denoisers {
			if dn.Name == name {
				filters[d.Scene] = dn.Filter(d.Denoise.Setting)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("scene %d: unknown denoiser %q", d.Scene, d.Denoise.Denoiser)
		}
	}
	enc := fd.Encode
	if enc == nil {
		preset := res.Encoder.Preset
		if preset == 0 { // a tuning.json from before the setup was saved
			preset = 6
		}
		enc = SvtAv1App("", preset, res.Encoder.Extra)
	}
	work := filepath.Join(dir, "final")
	chunks, err := EncodeChunks(ctx, FinalSpec{Src: src, WorkDir: work, FPS: fps, Frames: frames, Scenes: res.Scenes,
		CRF: crf, Filter: filters, Encode: enc, Parallel: fd.Parallel, Progress: fd.Progress})
	if err != nil {
		return nil, err
	}
	if err := JoinChunks(ctx, chunks, src, out); err != nil {
		return nil, err
	}
	film := res.FilmGrain
	if film != "" {
		gs := fd.Grav1
		if gs == "" {
			if gs, err = tools.Grav1synth(); err != nil {
				return nil, fmt.Errorf("film grain: %w", err)
			}
		}
		if err := os.WriteFile(filepath.Join(work, "film-grain.tbl"), []byte(film), 0o644); err != nil {
			return nil, err
		}
		if err := WriteFilmGrain(ctx, gs, out, film); err != nil {
			return nil, err
		}
	}
	// The film must play with grain where the tuning gave a scene grain: at
	// the check spots and every 10 min (#132: a film table of all zeros, then
	// one that stopped applying after a grainless scene).
	grained := map[int]bool{}
	for _, d := range res.Decisions {
		grained[d.Scene] = d.Grain.Table != "" && d.Grain.Scale > 0
	}
	at := append([]float64(nil), fd.CheckSpots...)
	for t := 300.0; t < res.Duration; t += 600 {
		at = append(at, t)
	}
	var want []float64
	for _, t := range at {
		for _, sc := range res.Scenes {
			if sc.Start <= t && t < sc.End && grained[sc.ID] {
				want = append(want, t)
			}
		}
	}
	if err := CheckGrainShown(ctx, out, film, want); err != nil {
		return nil, err
	}
	result := &FinalResult{Output: out}
	if len(fd.CheckSpots) > 0 {
		if result.Checks, err = EndToEndCheck(ctx, src, out, filepath.Join(dir, "check"), fd.CheckSpots, 4, fd.Score); err != nil {
			return result, fmt.Errorf("end-to-end check: %w", err)
		}
	}
	return result, nil
}

// NewScorer is the score the sweeps and the final check use: every metric
// (VMAF, CAMBI, XPSNR, softness, detail loss) and ColorVideoVDP when python
// has torch and pycvvdp (MKVAUTO_CVVDP_PYTHON, MKVAUTO_CVVDP_FRAMES). What
// cannot be scored is said once through warn and left out of the fit.
func NewScorer(ctx context.Context, warn func(msg string)) ScoreFunc {
	var cv *CVVDP
	c := CVVDP{}
	if n := os.Getenv("MKVAUTO_CVVDP_FRAMES"); n != "" {
		fmt.Sscan(n, &c.MaxFrames)
	}
	if err := c.Check(ctx); err != nil {
		warn(fmt.Sprintf("ColorVideoVDP not scored: %v", err))
	} else {
		c.CPU = !c.hasGPU(ctx)
		cv = &c
	}
	missing := map[string]bool{}
	var mu sync.Mutex
	return FullScore(cv, func(m string, err error) {
		mu.Lock()
		defer mu.Unlock()
		if !missing[m] {
			missing[m] = true
			warn(fmt.Sprintf("%s not scored: %v", m, err))
		}
	})
}

// RealOptions are the settings of the real steps (NewTuneDeps).
type RealOptions struct {
	// Src is the film. "" works without it, from a folder whose scene pass
	// is saved (scenes, groups and clips): each scene's grain is then
	// measured on its clip instead of on the film, so the grain tables differ
	// from the film's. For the reference check (reference_test.go).
	Src       string
	Meter     NoiseMeter // nil: PythonMeter{}
	Denoise   DenoiseOptions
	Preset    int               // SVT-AV1 preset of the sweeps and the final encode (default 8)
	Extra     map[string]string // further SVT-AV1 settings (nil: DefaultEncoderExtra)
	CRFs      []float64         // the coarse sweep's CRFs (default 18 to 46 in steps of 4)
	Score     ScoreFunc         // nil: VMAFScore
	Ask       func(ctx context.Context, plans []PresetPlan) (string, error)
	Progress  func(step string)
	NoClips   bool
	Denoisers []Denoiser
}

// NewTuneDeps wires the real steps: the scene pass (#124), the denoise search
// (#125), the encoder sweeps (#126) and the grain pass (#127). Work folders
// for the steps are made under the run's folder.
func NewTuneDeps(o RealOptions) TuneDeps {
	var noGPU sync.Once // asked once, by the first Vulkan nlmeans clip
	var gpuOK bool
	if o.Meter == nil {
		o.Meter = PythonMeter{}
	}
	if o.Denoisers == nil {
		o.Denoisers = ActiveDenoisers(context.Background())
	}
	if o.Preset == 0 {
		o.Preset = 8
	}
	if o.Extra == nil {
		o.Extra = DefaultEncoderExtra
	}
	if len(o.CRFs) == 0 {
		o.CRFs = []float64{18, 22, 26, 30, 34, 38, 42, 46}
	}
	if o.Score == nil {
		o.Score = VMAFScore
	}
	work := func(dir, name string) string { return filepath.Join(dir, "work", name) }
	var dir string
	dn := func(sub string) DenoiseOptions {
		d := o.Denoise
		d.Meter, d.WorkDir = o.Meter, work(dir, sub)
		if o.Denoisers != nil {
			d.Denoisers = o.Denoisers
		}
		return d
	}
	// dnOwn is dn with a work folder of its own, for searches side by side.
	dnOwn := func(sub string) (DenoiseOptions, error) {
		d := dn(sub)
		if err := os.MkdirAll(filepath.Dir(d.WorkDir), 0o755); err != nil {
			return d, err
		}
		var err error
		d.WorkDir, err = os.MkdirTemp(filepath.Dir(d.WorkDir), sub+"-")
		return d, err
	}
	// film is the source's frame rate; asked once.
	film := sync.OnceValues(func() (float64, error) {
		fps, _, err := TuneFilm(context.Background(), o.Src)
		return fps, err
	})
	// footage is where a scene's grain is measured: its stretch of the film,
	// or its clip when there is no film.
	footage := func(ctx context.Context, sc PassScene) (src string, chunk Chunk, fps float64, err error) {
		if o.Src == "" {
			clip := filepath.Join(dir, sc.Clip)
			fps, frames, err := TuneFilm(ctx, clip)
			return clip, Chunk{Scene: sc.ID, Frames: frames}, fps, err
		}
		if fps, err = film(); err != nil {
			return "", Chunk{}, 0, err
		}
		first := int(math.Round(sc.Start * fps))
		return o.Src, Chunk{Scene: sc.ID, First: first, Frames: int(math.Round(sc.End*fps)) - first}, fps, nil
	}
	// filterOf is a choice's filter. A folder tuned where the GPU was (#123:
	// gandalf) goes on elsewhere with the CPU nlmeans for the Vulkan one, as the
	// final encode does: the Vulkan software driver makes 0.35 frames a second.
	filterOf := func(ctx context.Context, c DenoiseChoice) (string, error) {
		if c.Denoiser == "" {
			return "", nil
		}
		if c.Denoiser == VulkanDenoiser.Name {
			noGPU.Do(func() { gpuOK, _ = GPUDenoise(ctx) })
			if !gpuOK {
				c.Denoiser = DefaultDenoisers[1].Name
			}
		}
		for _, d := range append(append([]Denoiser(nil), o.Denoisers...), AllDenoisers()...) {
			if d.Name == c.Denoiser {
				return d.Filter(c.Setting), nil
			}
		}
		return "", fmt.Errorf("unknown denoiser %q", c.Denoiser)
	}
	return TuneDeps{
		Encoder:  EncoderSetup{Preset: o.Preset, Extra: o.Extra},
		Stamp:    tuneStamp(o),
		Progress: o.Progress,
		Ask:      o.Ask,
		Scenes: func(ctx context.Context, d string) (*ScenePass, error) {
			dir = d
			if o.Src == "" {
				return savedPass(d)
			}
			return PassScenes(ctx, o.Src, d, ScenePassOptions{NoClips: o.NoClips})
		},
		Denoise: func(ctx context.Context, clip string) (DenoiseChoice, error) {
			opt, err := dnOwn("denoise")
			if err != nil {
				return DenoiseChoice{}, err
			}
			defer os.RemoveAll(opt.WorkDir)
			if opt.Size == nil && opt.Meter != nil && o.Denoise.Denoise == nil {
				opt.Size = quickSize // the winner is the smallest encode, not the strongest denoise
			}
			return TuneDenoise(ctx, clip, opt)
		},
		Members: func(ctx context.Context, c DenoiseChoice, clips []string) ([]int, error) {
			opt, err := dnOwn("denoise-members")
			if err != nil {
				return nil, err
			}
			defer os.RemoveAll(opt.WorkDir)
			failed, err := CheckMembers(ctx, c, clips, opt)
			var idx []int
			for _, f := range failed {
				for i, c := range clips {
					if c == f {
						idx = append(idx, i)
					}
				}
			}
			return idx, err
		},
		Apply: func(ctx context.Context, c DenoiseChoice, in, out string) error {
			if c.Denoiser == "" {
				return copyFile(in, out)
			}
			filter, err := filterOf(ctx, c)
			if err != nil {
				return err
			}
			return denoiseClip(ctx, in, out, filter)
		},
		Sweep: func(ctx context.Context, group int, clips []string) (GroupSweep, error) {
			r := SweepRunner{Score: o.Score, WorkDir: work(dir, fmt.Sprintf("sweep-%d", group))}
			defer os.RemoveAll(r.WorkDir)
			lo, hi := o.CRFs[0], o.CRFs[0]
			for _, c := range o.CRFs {
				lo, hi = min(lo, c), max(hi, c)
			}
			return r.AdaptiveSweep(ctx, group, clips, EncodeParams{Preset: o.Preset, Extra: o.Extra}, o.CRFs, DefaultMetrics, lo, hi)
		},
		Record: func(ctx context.Context, sc PassScene, c DenoiseChoice) (GrainRecord, error) {
			src, chunk, fps, err := footage(ctx, sc)
			if err != nil {
				return GrainRecord{}, err
			}
			filter, err := filterOf(ctx, c)
			if err != nil {
				return GrainRecord{}, err
			}
			return RecordGrain(ctx, src, chunk, fps, filter)
		},
		Grain: func(ctx context.Context, sc PassScene, c DenoiseChoice, rec GrainRecord, crf int) (SceneGrain, error) {
			src, _, fps, err := footage(ctx, sc)
			if err != nil {
				return SceneGrain{}, err
			}
			filter, err := filterOf(ctx, c)
			if err != nil {
				return SceneGrain{}, err
			}
			tmp, err := os.MkdirTemp("", "mkvauto-grain-")
			if err != nil {
				return SceneGrain{}, err
			}
			defer os.RemoveAll(tmp)
			return MissingGrain(ctx, rec, GrainSample{Src: src, FPS: fps, Filter: filter, CRF: crf,
				Encode: SvtAv1App("", o.Preset, o.Extra), WorkDir: tmp})
		},
	}
}

func copyFile(in, out string) error {
	b, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	return os.WriteFile(out, b, 0o644)
}

// TuneFilm is the frame rate and frame count of a film's first video
// stream, from its container (no decoding): what RunFinal needs.
func TuneFilm(ctx context.Context, path string) (fps float64, frames int, err error) {
	a, err := probe(ctx, path)
	if err != nil {
		return 0, 0, err
	}
	if a.FPS <= 0 || a.Duration <= 0 {
		return 0, 0, fmt.Errorf("%s: no frame rate or duration", path)
	}
	return a.FPS, int(a.Duration*a.FPS + 0.5), nil
}

// LoadTuning reads the result RunTuning saved in dir (tuning.json); an
// error means there is none (or it is damaged) and the film is tuned again.
func LoadTuning(dir string) (*TuningResult, error) {
	b, err := os.ReadFile(filepath.Join(dir, "tuning.json"))
	if err != nil {
		return nil, err
	}
	var r TuningResult
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("tuning.json: %w", err)
	}
	if r.Chosen == "" || len(r.Scenes) == 0 {
		return nil, errors.New("tuning.json is incomplete")
	}
	return &r, nil
}

// CheckSpots are three stretches of a film (at 20%, 50% and 80%) for the
// end-to-end check.
func CheckSpots(duration float64) []float64 {
	return []float64{duration * 0.2, duration * 0.5, duration * 0.8}
}

// BytesText and TimeText are sizes and times for people (logs, dialogs).
func BytesText(b float64) string      { return bytesText(b) }
func TimeText(d time.Duration) string { return timeText(d) }

// tuneStampVersion changes with an algorithm of the steps, so old finished
// units are not reused.
const tuneStampVersion = 5

// tuneStamp names what the real steps measure with.
func tuneStamp(o RealOptions) string {
	d := o.Denoise
	d.defaults()
	metricNames := ""
	for _, m := range DefaultMetrics {
		metricNames += m.Name + "," // floors and weights only affect the plan, not the measuring
	}
	names := ""
	denoisers := o.Denoisers
	if denoisers == nil {
		denoisers = DefaultDenoisers
	}
	for _, dn := range denoisers {
		names += fmt.Sprintf("%s(%s,%v);", dn.Name, dn.Filter(1.5), dn.Map)
	}
	// "grain ..." is what the grain pass before #123 had here; kept as it was,
	// for the checkpoints made with it. The grain has its own version.
	return fmt.Sprintf("v%d|preset %d %v|crfs %v|metrics %s|kept %g|step %g|fine %d|gain %g|excerpt %d|%s|grain {L:true C:0 S:4}|%v",
		tuneStampVersion, o.Preset, o.Extra, o.CRFs, metricNames, DefaultDetailKept, d.StepShare, d.FineSteps,
		d.MinGain, d.ExcerptFrames, names, o.NoClips)
}
