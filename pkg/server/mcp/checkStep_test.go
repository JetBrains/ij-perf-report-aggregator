package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	linuxGroup   = "Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
	windowsGroup = "Windows EC2 C6id.4xlarge or i4i.4xlarge (16 vCPU Xeon, 32 or 128 GB)"

	stepProject = "intellij_commit/findUsages/Library_getName"
	stepMetric  = "findUsages#mean_value"
)

// laneSpec describes the builds of one lane of a history fixture.
type laneSpec struct {
	machine   func(i int) string // agent of the i-th build
	mode      string             // column value: "" for the default mode
	buildType string
	firstID   uint32 // build ids are firstID, firstID+10, ...
	start     time.Time
	every     time.Duration
	values    []float64
}

// linuxInstance and windowsInstance name single-use cloud agents: a new one for every build.
func linuxInstance(i int) string {
	return fmt.Sprintf("intellij-linux-performance-aws-i-0%016x", 0xabc000+i)
}

func windowsInstance(i int) string {
	return fmt.Sprintf("intellij-windows-performance-mem-aws-i-0%016x", 0xdef000+i)
}

// history is a fixture of measurements in a perfintDev table (no installer link, no build components).
type history struct {
	series [][]any // rows of the series query, in insertion order
}

var historyStart = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

func (h *history) add(spec laneSpec) {
	for i, v := range spec.values {
		stamp := spec.start.Add(time.Duration(i) * spec.every).Format(stampLayout)
		h.series = append(h.series, []any{
			"perfintDev", "idea", stamp, spec.firstID + uint32(i)*10, v, uint16(0), uint16(0), uint16(0), uint32(0),
			spec.machine(i), spec.mode, spec.buildType,
		})
	}
}

// linux adds a lane of single-use Linux agents in the default mode, one build every six hours.
func (h *history) linux(values []float64) {
	h.add(laneSpec{machine: linuxInstance, buildType: "PerfTests_Linux", firstID: 1000, start: historyStart, every: 6 * time.Hour, values: values})
}

// locateRow renders the row of the build lookup for a build of the fixture.
func (h *history) locateRow(t *testing.T, buildID uint32) []any {
	t.Helper()
	for _, r := range h.series {
		if r[3] == buildID {
			return []any{r[0], r[1], buildID, "master", r[9], r[10], r[11], r[2], uint32(0)}
		}
	}
	t.Fatalf("build %d is not in the fixture", buildID)
	return nil
}

// located renders the answer of the build lookup: the reported build, and the previous one when one is named.
func (h *history) located(t *testing.T, current, previous uint32) fakeQueryResult {
	t.Helper()
	rows := [][]any{h.locateRow(t, current)}
	if previous != 0 {
		rows = append(rows, h.locateRow(t, previous))
	}
	return fakeQueryResult{rows: rows}
}

// commitRows renders the answer of the commit lookup: both ends of the change list for the builds of
// heads, the whole list for the builds of full, which are the ones compared commit by commit.
func commitRows(heads, full [][]any) fakeQueryResult {
	rows := slices.Clone(full)
	for _, head := range heads {
		if !slices.ContainsFunc(full, func(row []any) bool { return row[0] == head[0] }) {
			rows = append(rows, head)
		}
	}
	return fakeQueryResult{rows: rows}
}

// client queues the queries of one check_step call, in the order the tool issues them: the lookup of
// the reported pair, the series, and the commits.
func (h *history) client(t *testing.T, current, previous uint32, heads, full [][]any) *sdk.ClientSession {
	t.Helper()
	return newTestClient(t, []tableRef{{Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}},
		h.located(t, current, previous), fakeQueryResult{rows: h.series}, commitRows(heads, full))
}

func checkStepArgs(buildID uint32, extra map[string]any) map[string]any {
	args := map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": buildID}
	maps.Copy(args, extra)
	return args
}

// stepHistory is 30 builds at 1800 followed by 30 builds at 2050: a clear step at build 1300.
func stepHistory() *history {
	h := &history{}
	h.linux(slices.Concat(noisy(1, 30, 1800, 40), noisy(2, 30, 2050, 40)))
	return h
}

func reportedLane(t *testing.T, out checkStepOutput) laneStep {
	t.Helper()
	if len(out.Lanes) == 0 || !out.Lanes[0].ReportedLane {
		t.Fatalf("the lane of the reported build must come first: %+v", out.Lanes)
	}
	return out.Lanes[0]
}

func TestCheckStep_ClearStep(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	// Build 1300 lists three commits; the oldest is the head of build 1290, so two are new.
	cs := h.client(t, 1300, 1290,
		[][]any{commitsRow(1290, "head-1290", "tail-1290"), commitsRow(1300, "head-1300", "head-1290")},
		[][]any{{uint32(1290), uint32(2), []string{"head-1290", "tail-1290"}}, {uint32(1300), uint32(3), []string{"head-1300", "mid-1300", "head-1290"}}},
	)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, map[string]any{"prev_tc_build_id": 1290}), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictStep || lane.MachineGroup != linuxGroup || lane.Mode != "default" || lane.OS != "Linux" {
		t.Fatalf("lane = %s / %s (%s), verdict %q", lane.MachineGroup, lane.Mode, lane.OS, lane.Verdict)
	}
	if lane.Before.Builds != 30 || lane.After.Builds != 30 || lane.Before.Machines != 30 {
		t.Errorf("windows: before %+v after %+v", lane.Before, lane.After)
	}
	if lane.Before.Median < 1780 || lane.Before.Median > 1820 || lane.After.Median < 2030 || lane.After.Median > 2070 {
		t.Errorf("medians: %v → %v", lane.Before.Median, lane.After.Median)
	}
	if lane.Before.MAD <= 0 || lane.Before.Min < 1760 || lane.Before.Max > 1840 {
		t.Errorf("spread of before: %+v", lane.Before)
	}
	if lane.Shift == nil || lane.Shift.PairsHigherPct != 100 || lane.Shift.Pct < 12 || lane.Shift.Z < 5 {
		t.Errorf("shift = %+v", lane.Shift)
	}
	if lane.Persistence == nil || lane.Persistence.State != persists || lane.Persistence.BeyondMedian != "30 of 30 above" {
		t.Errorf("persistence = %+v", lane.Persistence)
	}
	cp := lane.ChangePoint
	if cp == nil || cp.OffsetBuilds != 0 || cp.LastBefore.BuildID != 1290 || cp.FirstAfter.BuildID != 1300 {
		t.Fatalf("change point must bracket the reported build: %+v", cp)
	}
	if cp.Commits == nil || cp.Commits.Range != "head-1290..head-1300" || cp.Commits.NewCommits == nil || *cp.Commits.NewCommits != 2 ||
		!strings.HasPrefix(cp.Commits.Basis, "exact") {
		t.Errorf("commits between the bracketing builds: %+v", cp.Commits)
	}
	if len(lane.ValuesBefore) != 30 || len(lane.ValuesAfter) != 30 || len(lane.BuildsAround) != 2*aroundBuilds+1 {
		t.Errorf("series of the reported lane: %d before, %d after, %d around", len(lane.ValuesBefore), len(lane.ValuesAfter), len(lane.BuildsAround))
	}

	cur, prev := out.Reported.Current, out.Reported.Previous
	if cur.BuildID != 1300 || cur.Percentile == nil || *cur.Percentile != 100 || cur.RobustZ == nil || *cur.RobustZ < 3 {
		t.Errorf("the reported value must sit above the whole before window: %+v", cur)
	}
	if prev == nil || prev.BuildID != 1290 || prev.Percentile == nil || *prev.Percentile > 99 || prev.RobustZ == nil || *prev.RobustZ > 2 || *prev.RobustZ < -2 {
		t.Errorf("the previous value must sit inside the before window: %+v", prev)
	}
	if !strings.HasPrefix(out.Reported.Comparable, "yes") || out.Reported.CommitsBetween == nil || out.Reported.CommitsBetween.Range != "head-1290..head-1300" {
		t.Errorf("reported pair: %+v", out.Reported)
	}
	for _, want := range []string{"STEP", "at the reported build", "percentile 100", "30 builds before and 30 after"} {
		if !strings.Contains(out.Answer, want) {
			t.Errorf("answer misses %q: %s", want, out.Answer)
		}
	}
	if len(out.HowToRead) == 0 || out.Source != "perfintDev.idea" || out.Branch != "master" {
		t.Errorf("legend/source/branch: %d / %q / %q", len(out.HowToRead), out.Source, out.Branch)
	}
}

func TestCheckStep_PureNoiseIsNoStep(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(noisy(3, 60, 1800, 40))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictNoStep || lane.ChangePoint != nil {
		t.Fatalf("noise judged %q with change point %+v", lane.Verdict, lane.ChangePoint)
	}
	if lane.Shift == nil || lane.Shift.PairsHigherPct < 30 || lane.Shift.PairsHigherPct > 70 || lane.Shift.Pct > 2 || lane.Shift.Pct < -2 {
		t.Errorf("shift of a flat series = %+v", lane.Shift)
	}
	// Without prev_tc_build_id the pair is the reported build and its predecessor in the lane.
	if out.Reported.Previous == nil || out.Reported.Previous.BuildID != 1290 {
		t.Errorf("previous build = %+v, want 1290", out.Reported.Previous)
	}
	if !strings.Contains(out.Answer, "NO STEP") || !strings.Contains(lane.Summary, "within noise") {
		t.Errorf("answer = %s", out.Answer)
	}
}

// The failure this tool exists for: two pools with different levels share one series. Each is flat,
// but the share of Windows builds grows at the reported build, so the pooled series steps up and a
// pair across the pools differs threefold.
func TestCheckStep_MixedPoolsFlatWithinEachPool(t *testing.T) {
	t.Parallel()
	h := &history{}
	linux := noisy(4, 44, 1000, 20)
	windows := noisy(5, 44, 3000, 60)
	// Before the reported build: Linux every 6 hours, Windows once a day. After it: the reverse.
	h.add(laneSpec{machine: linuxInstance, buildType: "PerfTests_Linux", firstID: 1000, start: historyStart, every: 6 * time.Hour, values: linux[:36]})
	h.add(laneSpec{machine: windowsInstance, buildType: "PerfTests_Windows", firstID: 5001, start: historyStart.Add(time.Hour), every: 24 * time.Hour, values: windows[:8]})
	flip := historyStart.Add(9 * 24 * time.Hour)
	h.add(laneSpec{machine: windowsInstance, buildType: "PerfTests_Windows", firstID: 6001, start: flip, every: 6 * time.Hour, values: windows[8:]})
	h.add(laneSpec{machine: func(i int) string { return linuxInstance(100 + i) }, buildType: "PerfTests_Linux", firstID: 7000, start: flip.Add(time.Hour), every: 24 * time.Hour, values: linux[36:]})

	// The pooled series, as a history without the machine dimension shows it, has a clear step: the
	// builds before the flip against the builds after it, whatever their pool.
	before := slices.Concat(linux[:36], windows[:8])
	after := slices.Concat(linux[36:], windows[8:])
	if compareSides(before, after).strength != shiftClear {
		t.Fatal("the fixture must look like a step when the pools are mixed")
	}

	// Reported: the first Windows build after the flip, compared with the Linux build right before it.
	cs := h.client(t, 6001, 1350, nil, nil)
	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(6001, map[string]any{"prev_tc_build_id": 1350}), &out)

	if len(out.Lanes) != 2 {
		t.Fatalf("lanes = %d, want Windows and Linux", len(out.Lanes))
	}
	lane := reportedLane(t, out)
	if lane.MachineGroup != windowsGroup || lane.OS != "Windows" || lane.Verdict != verdictNoStep {
		t.Errorf("reported lane = %s, verdict %q", lane.MachineGroup, lane.Verdict)
	}
	if other := out.Lanes[1]; other.MachineGroup != linuxGroup || other.Verdict != verdictNoStep || other.ReportedLane {
		t.Errorf("other lane = %s, verdict %q", other.MachineGroup, other.Verdict)
	}
	if !strings.HasPrefix(out.Reported.Comparable, "NO") {
		t.Errorf("a pair across pools must be flagged, got %q", out.Reported.Comparable)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "NOT COMPARABLE PAIR") {
		t.Errorf("notes = %q", notes)
	}
	if !strings.Contains(out.Answer, "NO STEP") || !strings.Contains(out.Answer, "not comparable") {
		t.Errorf("answer = %s", out.Answer)
	}
	// Each value is ordinary in its own lane.
	if cur := out.Reported.Current; cur.RobustZ == nil || *cur.RobustZ > 2 || *cur.RobustZ < -2 {
		t.Errorf("reported value in its lane: %+v", cur)
	}
}

func TestCheckStep_StepBeforeTheReportedBuild(t *testing.T) {
	t.Parallel()
	h := &history{}
	// The level changed at build 1240; build 1300 is reported, six builds later.
	h.linux(slices.Concat(noisy(6, 24, 1800, 30), noisy(7, 36, 2100, 30)))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictElsewhere {
		t.Fatalf("verdict = %q, want %q: %s", lane.Verdict, verdictElsewhere, lane.Summary)
	}
	cp := lane.ChangePoint
	if cp == nil || cp.OffsetBuilds != -6 || cp.LastBefore.BuildID != 1230 || cp.FirstAfter.BuildID != 1240 || cp.AmbiguousBuilds != 0 {
		t.Fatalf("change point = %+v", cp)
	}
	if !strings.Contains(cp.Position, "6 build(s) BEFORE") || !strings.Contains(out.Answer, "NOT AT THE REPORTED BUILD") {
		t.Errorf("position %q, answer %s", cp.Position, out.Answer)
	}
}

func TestCheckStep_TemporaryShiftNamesTheBuildItEndedAt(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(slices.Concat(noisy(8, 30, 1800, 30), noisy(9, 8, 2100, 30), noisy(10, 22, 1800, 30)))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictTemporary {
		t.Fatalf("verdict = %q: %s", lane.Verdict, lane.Summary)
	}
	if !strings.Contains(lane.Summary, "8 consecutive build(s)") || !strings.Contains(lane.Summary, "came back at build 1380") {
		t.Errorf("summary = %s", lane.Summary)
	}
}

// The production case behind minReturnBuilds: a regression that stayed, whose after window ended with
// three lower builds. Three builds cannot show a return, so it is a step with the doubt spelled out.
func TestCheckStep_FewLowBuildsAtTheEndOfTheWindowAreNoReturn(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(slices.Concat(noisy(8, 30, 1800, 30), noisy(9, 27, 2100, 30), []float64{1790, 1810, 1805}))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictStep || lane.Persistence == nil || lane.Persistence.State != persists {
		t.Fatalf("verdict = %q, persistence %+v: %s", lane.Verdict, lane.Persistence, lane.Summary)
	}
	for _, want := range []string{"POSSIBLY FIXED near the end of the window", "the newest 3 build(s), from build 1570", "after 27 build(s) away from it"} {
		if !strings.Contains(lane.Summary, want) {
			t.Errorf("summary misses %q: %s", want, lane.Summary)
		}
	}
}

// A return decided by the newest builds needs minReturnBuilds of them too: with nine builds after the
// reported one, the newest third is three builds.
func TestCheckStep_ReturnOfAShortAfterWindowIsUnknown(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(slices.Concat(noisy(8, 30, 1800, 30), noisy(9, 5, 2100, 30), []float64{1960, 1790, 1810, 1805}))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict == verdictTemporary {
		t.Fatalf("four builds back must not make a temporary shift: %s", lane.Summary)
	}
	if lane.Persistence == nil || !strings.Contains(lane.Persistence.State, "too few to call a return") {
		t.Errorf("persistence = %+v", lane.Persistence)
	}
}

// A step that the ranks are sure of and that is under 1% of the level: 2090 → 2106 MB.
func TestCheckStep_ClearButSmallStepIsFlagged(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(slices.Concat(noisy(11, 30, 2090, 3), noisy(12, 30, 2106, 3)))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictStep || !lane.SmallShift {
		t.Fatalf("verdict = %q, small_shift = %v: %s", lane.Verdict, lane.SmallShift, lane.Summary)
	}
	if !strings.Contains(out.Answer, "STEP, clear but small (0.8% of the level") {
		t.Errorf("answer = %s", out.Answer)
	}

	var large checkStepOutput
	callToolOK(t, stepHistory().client(t, 1300, 0, nil, nil), "check_step", checkStepArgs(1300, nil), &large)
	if largeLane := reportedLane(t, large); largeLane.SmallShift || strings.Contains(largeLane.Summary, "but small") {
		t.Errorf("a +14%% step is not small: %s", largeLane.Summary)
	}
}

// A timer in whole milliseconds where most builds tie: the noise unit is about a millisecond, so a
// build one millisecond above the median is an ordinary one.
func TestCheckStep_TiedValuesKeepASaneNoiseUnit(t *testing.T) {
	t.Parallel()
	pattern := []float64{22, 22, 23, 22, 21, 22, 22, 24, 22, 23}
	h := &history{}
	h.linux(slices.Concat(slices.Repeat(pattern, 3), []float64{23}, slices.Repeat(pattern, 3)[1:]))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictNoStep || lane.Before.MAD != 0 {
		t.Fatalf("verdict = %q, mad = %v: %s", lane.Verdict, lane.Before.MAD, lane.Summary)
	}
	if !strings.Contains(lane.Summary, "noise unit 1.05 ") {
		t.Errorf("summary = %s", lane.Summary)
	}
	if z := out.Reported.Current.RobustZ; z == nil || *z < 0.9 || *z > 1 {
		t.Errorf("robust z of a build 1 ms above the median = %v", z)
	}
	if !strings.Contains(lane.Persistence.Spikes, "0 of 30 before") {
		t.Errorf("spikes = %s", lane.Persistence.Spikes)
	}
}

// sparseHistory is a lane that runs every five days: the default 45 days hold 4 builds before build 1300.
func sparseHistory() *history {
	h := &history{}
	h.add(laneSpec{
		machine: linuxInstance, buildType: "PerfTests_Linux", firstID: 1000, start: historyStart.AddDate(0, 0, -150), every: 120 * time.Hour,
		values: slices.Concat(noisy(1, 30, 1800, 40), noisy(2, 8, 2050, 40)),
	})
	return h
}

func TestCheckStep_WidensTheDefaultWindowOfASparseLane(t *testing.T) {
	t.Parallel()
	h := sparseHistory()
	narrow := h.series[26:] // what 45 days before build 1300 hold: 4 builds
	centre := h.locateRow(t, 1300)[7]
	cs := newTestClient(t, []tableRef{devIdea},
		h.located(t, 1300, 0),
		fakeQueryResult{rows: narrow, verify: func(_ string, args []any) error {
			if !slices.Contains(args, defaultStepDays) || slices.Contains(args, widerStepDays) {
				return fmt.Errorf("the first query takes the default window: %v", args)
			}
			return nil
		}},
		fakeQueryResult{rows: h.series, verify: func(_ string, args []any) error {
			// Only the side that is short grows: the after side holds 8 builds.
			want := []any{centre, widerStepDays, centre, defaultStepDays}
			if i := slices.Index(args, centre); i < 0 || !slices.Equal(args[i:i+4], want) {
				return fmt.Errorf("the second query widens the before side only: %v", args)
			}
			return nil
		}},
		fakeQueryResult{},
	)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictStep || lane.Before.Builds != 30 || lane.After.Builds != 8 {
		t.Fatalf("verdict = %q over %d and %d builds: %s", lane.Verdict, lane.Before.Builds, lane.After.Builds, lane.Summary)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "only 4 build(s) of the lane before the reported build and 8 from it on") || !strings.Contains(notes, "180 days before to 45 days after") {
		t.Errorf("notes = %q", notes)
	}
}

func TestCheckStep_ExplicitDaysAreNotWidened(t *testing.T) {
	t.Parallel()
	h := sparseHistory()
	cs := newTestClient(t, []tableRef{devIdea}, h.located(t, 1300, 0), fakeQueryResult{rows: h.series[26:]}, fakeQueryResult{})

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, map[string]any{"days": 45}), &out)

	if lane := reportedLane(t, out); lane.Verdict != verdictTooFew || lane.Before.Builds != 4 {
		t.Fatalf("verdict = %q over %d builds before", lane.Verdict, lane.Before.Builds)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "pass a larger days (max 365)") {
		t.Errorf("notes = %q", notes)
	}
}

// The side after the build grows only when its window ended in the past: a build of this week has no
// later builds anywhere, and a second query would find the same two.
func TestCheckStep_WidensAfterTheBuildOnlyWhenTheWindowEnded(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(append(noisy(11, 30, 1800, 30), 2100, 2090))
	series := fakeQueryResult{rows: h.series}

	recent := newTestService(&fakeDriver{queue: []fakeQueryResult{h.located(t, 1300, 0), series, {}}}, []tableRef{devIdea})
	var fresh checkStepOutput
	callToolOK(t, connectClient(t, recent), "check_step", checkStepArgs(1300, nil), &fresh)
	if strings.Contains(joinNotes(fresh.Notes), "was widened") {
		t.Errorf("a recent build must not be looked for further: %v", fresh.Notes)
	}

	old := newTestService(&fakeDriver{queue: []fakeQueryResult{h.located(t, 1300, 0), series, series, {}}}, []tableRef{devIdea})
	old.now = func() time.Time { return testNow.AddDate(0, 6, 0) }
	var aged checkStepOutput
	callToolOK(t, connectClient(t, old), "check_step", checkStepArgs(1300, nil), &aged)
	if notes := joinNotes(aged.Notes); !strings.Contains(notes, "45 days before to 180 days after") {
		t.Errorf("notes = %q", notes)
	}
	if lane := reportedLane(t, aged); lane.Verdict != verdictTooFew {
		t.Errorf("verdict = %q", lane.Verdict)
	}
}

// An agent that checks a build asks for its siblings and its neighbours next: the build is looked up once.
func TestLocateBuild_IsRememberedBetweenCalls(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	db := &fakeDriver{queue: []fakeQueryResult{
		h.located(t, 1300, 0), {rows: h.series}, {}, // check_step
		{rows: h.series}, {}, // list_builds: no lookup
	}}
	cs := connectClient(t, newTestService(db, []tableRef{devIdea}))

	var step checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &step)
	var builds listBuildsOutput
	callToolOK(t, cs, "list_builds", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300}, &builds)

	lookups := 0
	for _, call := range db.calls {
		if strings.Contains(call.sql, "tc_build_id in ?") {
			lookups++
		}
	}
	if lookups != 1 || !strings.Contains(builds.Centre, "build 1300") {
		t.Errorf("%d build lookups for two calls about build 1300, centre %q", lookups, builds.Centre)
	}
}

func TestCheckStep_TooFewBuildsAfter(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(append(noisy(11, 30, 1800, 30), 2100, 2090))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictTooFew || lane.After.Builds != 2 {
		t.Fatalf("verdict = %q with %d after builds", lane.Verdict, lane.After.Builds)
	}
	// Two builds cannot show a level, but the answer still says how unusual the value is.
	if !strings.Contains(out.Answer, "TOO FEW BUILDS") || !strings.Contains(out.Answer, "outside the usual range") {
		t.Errorf("answer = %s", out.Answer)
	}
	if lane.Persistence == nil || !strings.Contains(lane.Persistence.State, "no shift") {
		t.Errorf("persistence = %+v", lane.Persistence)
	}
}

// TestCheckStep_StepElsewhereNeedsALevelAtTheReportedBuild: the newest build of a lane whose level
// changed ten builds earlier has no level of its own yet; the earlier change point is reported, but
// it does not clear the reported build.
func TestCheckStep_StepElsewhereNeedsALevelAtTheReportedBuild(t *testing.T) {
	t.Parallel()
	h := &history{}
	h.linux(slices.Concat(noisy(15, 20, 1800, 30), noisy(16, 10, 2100, 30), []float64{2110, 2095}))
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if lane.Verdict != verdictTooFew || lane.After.Builds != 2 {
		t.Fatalf("verdict = %q with %d after builds: %s", lane.Verdict, lane.After.Builds, lane.Summary)
	}
	if cp := lane.ChangePoint; cp == nil || cp.OffsetBuilds != -10 || cp.FirstAfter.BuildID != 1200 {
		t.Errorf("the earlier change point must still be reported: %+v", cp)
	}
	if !strings.Contains(out.Answer, "TOO FEW BUILDS") || strings.Contains(out.Answer, "not the cause") {
		t.Errorf("answer = %s", out.Answer)
	}
}

func TestCheckStep_SameRevisionBuildsAreControls(t *testing.T) {
	t.Parallel()
	h := &history{}
	values := noisy(12, 60, 1800, 40)
	values[30] = 2000 // the reported build: one high value on unchanged code
	h.linux(values)
	// Build 1310 reported the metric twice (two values of one run): it is one twin all the same.
	twice := slices.Clone(h.series[31])
	twice[4] = 1700.0
	h.series = append(h.series, twice)
	// A Windows twin of the reported revision.
	h.add(laneSpec{machine: windowsInstance, buildType: "PerfTests_Windows", firstID: 9001, start: historyStart.Add(181 * time.Hour), every: time.Hour, values: []float64{3000}})
	heads := [][]any{
		commitsRow(1300, "rev-A", "rev-A-tail"), commitsRow(1310, "rev-A", "rev-A-tail"), commitsRow(1320, "rev-A", "rev-A-tail"),
		commitsRow(9001, "rev-A", "rev-A-tail"), commitsRow(1290, "rev-0", "rev-0-tail"),
	}
	cs := h.client(t, 1300, 0, heads, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	rev := out.SameRevision
	if rev == nil || rev.Current == nil || rev.Current.LastCommit != "rev-A" || rev.Current.SameLaneBuilds != 2 || len(rev.Current.Builds) != 3 {
		t.Fatalf("same revision = %+v", rev)
	}
	sameLane := 0
	for _, b := range rev.Current.Builds {
		if b.SameLane {
			sameLane++
		} else if b.BuildID != 9001 || b.MachineGroup != windowsGroup {
			t.Errorf("the twin on another pool must be marked as not comparable: %+v", b)
		}
	}
	if sameLane != 2 || !strings.Contains(rev.Current.Summary, "run-to-run noise") || !strings.Contains(rev.Current.Summary, "outside it") {
		t.Errorf("summary = %s", rev.Current.Summary)
	}
	if !strings.Contains(out.Answer, "Same-revision control") {
		t.Errorf("the answer must quote the same-code control: %s", out.Answer)
	}
	if out.Reported.CommitsBetween == nil || out.Reported.CommitsBetween.Range != "rev-0..rev-A" {
		t.Errorf("commits between the pair: %+v", out.Reported.CommitsBetween)
	}
	if lane := reportedLane(t, out); lane.Verdict != verdictNoStep {
		t.Errorf("one high build is not a step, got %q", lane.Verdict)
	}
}

func TestCheckStep_MixedBuildConfigurationsAreNamed(t *testing.T) {
	t.Parallel()
	h := &history{}
	values := noisy(13, 60, 2400, 30)
	h.add(laneSpec{
		machine: linuxInstance, firstID: 1000, start: historyStart, every: 6 * time.Hour, values: values,
		buildType: "PerfTests_SmallSuite",
	})
	// Every third build belongs to another configuration that runs a larger suite and is slower.
	for i := range h.series {
		if i%3 == 0 {
			h.series[i][11] = "PerfTests_FullSuite"
			h.series[i][4] = values[i] + 900
		}
	}
	cs := h.client(t, 1300, 0, nil, nil)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)

	lane := reportedLane(t, out)
	if len(lane.BuildTypes) != 2 || lane.BuildTypes[0].Name != "PerfTests_SmallSuite" || lane.BuildTypes[0].Builds != 20 {
		t.Fatalf("levels per configuration = %+v", lane.BuildTypes)
	}
	notes := joinNotes(out.Notes)
	if !strings.Contains(notes, "MIXED BUILD CONFIGURATIONS") || !strings.Contains(notes, `build_type`) || !strings.Contains(notes, "PerfTests_FullSuite") {
		t.Errorf("notes = %q", notes)
	}
	if lane.BuildsAround[0].BuildType == "" {
		t.Errorf("rows of a lane with several configurations must carry theirs: %+v", lane.BuildsAround[0])
	}
}

func TestCheckStep_ReusedMachinesWithDifferentLevelsAreNamed(t *testing.T) {
	t.Parallel()
	h := &history{}
	values := noisy(14, 60, 1500, 15)
	agent := func(i int) string { return fmt.Sprintf("intellij-linux-hw-hetzner-agent-%d", 260+i%3) }
	for i := range values {
		if i%3 == 1 {
			values[i] += 200 // agent-261 is slower
		}
	}
	h.add(laneSpec{machine: agent, buildType: "PerfTests_Hetzner", firstID: 1000, start: historyStart, every: 6 * time.Hour, values: values})
	cs := h.client(t, 1310, 0, nil, nil) // build 31 ran on agent-261

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1310, nil), &out)

	lane := reportedLane(t, out)
	if lane.MachineGroup != "linux-blade-hetzner" || lane.Before.Machines != 3 || len(lane.MachineLevel) != 3 {
		t.Fatalf("lane = %+v", lane)
	}
	notes := joinNotes(out.Notes)
	for _, want := range []string{"MACHINES DIFFER", "intellij-linux-hw-hetzner-agent-261", `machine="intellij-linux-hw-hetzner-agent-261"`} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q: %s", want, notes)
		}
	}
}

func TestCheckStep_QueriesTheLaneHistoryAroundTheBuild(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	locate := h.locateRow(t, 1300)
	locate[3] = "262" // the build ran on a release branch
	cs := newTestClient(t, []tableRef{devIde, {Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}},
		fakeQueryResult{
			rows: [][]any{locate},
			verify: func(sql string, args []any) error {
				if !strings.Contains(sql, "where project = ? and tc_build_id in ?") || strings.Contains(sql, "array join") {
					return fmt.Errorf("the build lookup must not read measures: %s", sql)
				}
				if !strings.Contains(sql, "and generated_time > subtractDays(now(), ?)") || !slices.Contains(args, locateRecentDays) {
					return fmt.Errorf("the build is looked up among the recent builds first: %s", sql)
				}
				if !strings.Contains(sql, "from perfintDev.ide ") || !strings.Contains(sql, "from perfintDev.idea ") {
					return errors.New("the build is looked up in every table")
				}
				if !slices.Contains(args, stepProject) {
					return errors.New("expected the project in the lookup")
				}
				return nil
			},
		},
		fakeQueryResult{
			rows: h.series,
			verify: func(sql string, args []any) error {
				if strings.Contains(sql, "from perfintDev.ide ") {
					return errors.New("the series must be read only from the table of the build")
				}
				for _, want := range []string{
					"generated_time >= subtractDays(toDateTime(?), ?) and generated_time <= addDays(toDateTime(?), ?)",
					"and branch = ?", "and mode = ?", "and tc_build_type like ?",
					// Reports without the metric are dropped before the join expands their measures.
					"where project = ? and has(`measures.name`, ?) and m_name = ?",
				} {
					if !strings.Contains(sql, want) {
						return fmt.Errorf("series sql misses %q: %s", want, sql)
					}
				}
				if !strings.Contains(sql, "and (machine like 'intellij-linux-performance-aws-i-%'") {
					return fmt.Errorf("machine_group must select the agents of the group: %s", sql)
				}
				for _, want := range []any{"262", h.locateRow(t, 1300)[7], 20, "", "PerfTests_Linux"} {
					if !slices.Contains(args, want) {
						return fmt.Errorf("series args miss %v: %v", want, args)
					}
				}
				if got, want := strings.Count(sql, "?"), len(args); got != want {
					return fmt.Errorf("%d placeholders, %d args", got, want)
				}
				return nil
			},
		},
		fakeQueryResult{},
	)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, map[string]any{
		"machine_group": linuxGroup, "mode": "default", "build_type": "PerfTests_Linux", "days": 20, "window": 12,
	}), &out)
	if out.Branch != "262" {
		t.Errorf("branch = %q, want the branch of the build", out.Branch)
	}
	if lane := reportedLane(t, out); lane.Before.Builds != 12 || lane.After.Builds != 12 {
		t.Errorf("window=12 must take 12 builds on each side, got %d and %d", lane.Before.Builds, lane.After.Builds)
	}
}

func TestCheckStep_UnknownBuildSuggestsProjects(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIde},
		fakeQueryResult{}, // the build has no run of this project among the recent builds...
		fakeQueryResult{verify: func(sql string, _ []any) error { // ...nor in the whole history
			if strings.Contains(sql, "subtractDays") {
				return fmt.Errorf("the second lookup must read the whole history: %s", sql)
			}
			return nil
		}},
		fakeQueryResult{rows: [][]any{{stepProject}, {"intellij_commit/findUsages/String_toString"}, {"spring_boot/completion"}}},
	)

	res := callTool(t, cs, "check_step", map[string]any{"project": "intellij_commit/findUsage/Library_getNam", "metric_name": stepMetric, "tc_build_id": 1300}, nil)
	msg := errorText(t, res)
	for _, want := range []string{"tc_build_id=1300 has no run of project", "similar name", stepProject} {
		if !strings.Contains(msg, want) {
			t.Errorf("error misses %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "spring_boot") {
		t.Errorf("an unrelated project must not be suggested: %s", msg)
	}
}

func TestCheckStep_UnknownMetricSuggestsNames(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{{Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{}, // no value of the metric
		fakeQueryResult{rows: [][]any{{stepMetric}, {"findUsages"}, {"JVM.totalCpuTimeMs"}}},
	)

	res := callTool(t, cs, "check_step", map[string]any{"project": stepProject, "metric_name": "findUsage#mean", "tc_build_id": 1300}, nil)
	msg := errorText(t, res)
	for _, want := range []string{`no value of metric_name="findUsage#mean"`, "similar name", stepMetric} {
		if !strings.Contains(msg, want) {
			t.Errorf("error misses %q: %s", want, msg)
		}
	}
}

func TestCheckStep_FilterThatExcludesEverythingListsTheLanes(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{{Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{}, // the filter matches no build
		fakeQueryResult{rows: [][]any{{"perfintDev", "idea", linuxGroup, "", uint32(60), uint32(60)}}},
	)

	res := callTool(t, cs, "check_step", checkStepArgs(1300, map[string]any{"machine_group": "linux-blade"}), nil)
	msg := errorText(t, res)
	for _, want := range []string{"The filters exclude every build", fmt.Sprintf("machine_group=%q", linuxGroup), `mode="default"`, "60 builds on 60 machines"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error misses %q: %s", want, msg)
		}
	}
}

func TestCheckStep_CommitLookupFailureIsNoted(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{{Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{rows: h.series},
		fakeQueryResult{queryErr: errors.New("clickhouse: table installer doesn't exist")},
	)

	var out checkStepOutput
	callToolOK(t, cs, "check_step", checkStepArgs(1300, nil), &out)
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "unknown, not absent") {
		t.Errorf("a failed commit lookup must be reported, got %q", notes)
	}
	// The statistics do not depend on the commits.
	if lane := reportedLane(t, out); lane.Verdict != verdictStep || lane.ChangePoint == nil || lane.ChangePoint.Commits == nil ||
		lane.ChangePoint.Commits.Range != "" {
		t.Errorf("lane = %+v", lane)
	}
	if out.SameRevision != nil {
		t.Errorf("same-revision builds cannot be known without commits: %+v", out.SameRevision)
	}
}

func TestCheckStep_RequiresProjectMetricAndBuild(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{anyTable})
	cases := map[string]map[string]any{
		"project is required":     {"project": "", "metric_name": "m", "tc_build_id": 1},
		"metric_name is required": {"project": "p", "metric_name": "", "tc_build_id": 1},
		"positive TeamCity":       {"project": "p", "metric_name": "m", "tc_build_id": 0},
	}
	for want, args := range cases {
		if msg := errorText(t, callTool(t, cs, "check_step", args, nil)); !strings.Contains(msg, want) {
			t.Errorf("want %q, got %q", want, msg)
		}
	}
}

// The answer of the first call of every analysis must leave room in the output limit of the agent
// (about 25 KB) even for a project with many lanes.
func TestCheckStep_AnswerStaysSmall(t *testing.T) {
	t.Parallel()
	h := &history{}
	for lane := range 7 {
		h.add(laneSpec{
			machine: func(i int) string {
				return fmt.Sprintf("intellij-linux-performance-pool%d-aws-i-0%016x", lane, 0xabc000+i)
			},
			buildType: fmt.Sprintf("ijplatform_master_PerformanceTests_Suite%d", lane%2),
			firstID:   uint32(1000 + lane), start: historyStart.Add(time.Duration(lane) * time.Minute), every: 6 * time.Hour,
			values: slices.Concat(noisy(uint32(20+lane), 40, 1800, 40), noisy(uint32(40+lane), 40, 2050, 40)),
		})
	}
	// Every lane has a build of every revision: build ids are 1000+lane, 1010+lane, ...
	heads := make([][]any, 0, len(h.series))
	for lane := range uint32(7) {
		for i := range uint32(80) {
			heads = append(heads, commitsRow(1000+lane+i*10, fmt.Sprintf("head-%d", i), fmt.Sprintf("tail-%d", i)))
		}
	}
	cs := h.client(t, 1400, 1390, heads, nil)

	res, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: "check_step", Arguments: checkStepArgs(1400, map[string]any{"prev_tc_build_id": 1390})})
	if err != nil || res.IsError {
		t.Fatalf("call failed: %v %+v", err, res)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 16000 {
		var parts map[string]json.RawMessage
		_ = json.Unmarshal(raw, &parts)
		for name, part := range parts {
			t.Logf("%s: %d bytes", name, len(part))
		}
		t.Errorf("answer is %d bytes, want at most 16000", len(raw))
	}
	var out checkStepOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Lanes) != maxStepLanes || !strings.Contains(joinNotes(out.Notes), "lanes not shown") {
		t.Errorf("lanes = %d, notes = %v", len(out.Lanes), out.Notes)
	}
}
