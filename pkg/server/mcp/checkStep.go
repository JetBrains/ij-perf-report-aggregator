package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const checkStepDescription = "START HERE for any reported regression or improvement: one call says whether the change is a persistent " +
	"level shift on comparable machines or within the noise. Pass project, metric_name and tc_build_id (the build whose value was " +
	"reported — currentBuildId), plus prev_tc_build_id when the report names the build it was compared with. " +
	"The tool finds the machine group and test mode the build ran in, and for every lane (machine group + mode) of the project returns: " +
	"builds, median, spread (MAD) and min/max in an equal window before and after the build, where both reported values sit in the " +
	"'before' distribution (percentile, robust z), whether the shift persists in the following builds, the two builds that bracket the " +
	"strongest change point with the commit range between them, and the other builds of the same revision as controls. " +
	"Read `answer` first, then the `verdict` and `summary` of the lane the build ran in; `how_to_read` explains every number. " +
	"Do not replace it with a pair comparison or a t-test of a few values: one build being high says nothing about the level. " +
	"Follow up with compare_siblings (is it this test only, or the whole pool/platform?) and list_builds (bisect table) when needed."

// addStepTools registers the tools that answer a regression question from the metric history.
func (s *service) addStepTools(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{Name: "check_step", Description: checkStepDescription}, s.checkStep)
	sdk.AddTool(server, &sdk.Tool{Name: "list_builds", Description: listBuildsDescription}, s.listBuilds)
	sdk.AddTool(server, &sdk.Tool{Name: "compare_siblings", Description: compareSiblingsDescription}, s.compareSiblings)
}

type checkStepInput struct {
	Project      string `json:"project"                    jsonschema:"Project name, exact match"`
	MetricName   string `json:"metric_name"                jsonschema:"Metric name, exact match"`
	BuildID      int64  `json:"tc_build_id"                jsonschema:"TeamCity build id of the reported change: the first build with the new value (currentBuildId of a degradation report)"`
	PrevBuildID  int64  `json:"prev_tc_build_id,omitempty" jsonschema:"TeamCity build id the reported build was compared with (prevBuildId). Omitted: the build before it in the same lane."`
	Branch       string `json:"branch,omitempty"           jsonschema:"Branch of the history. Omitted: the branch of tc_build_id."`
	MachineGroup string `json:"machine_group,omitempty"    jsonschema:"Restrict the check to one machine group (a machine_group value of a result). Omitted: every lane, the lane of the build first."`
	Machine      string `json:"machine,omitempty"          jsonschema:"Restrict the check to machines matching a LIKE pattern or one exact agent name. Only useful for pools of fixed, reused agents (e.g. intellij-linux-hw-hetzner-agent-266); single-use cloud instances run one build each."`
	Mode         string `json:"mode,omitempty"             jsonschema:"Restrict the check to one test mode, e.g. \"split\"; \"default\" selects the runs without a mode. Omitted: every mode, each as its own lane."`
	BuildType    string `json:"build_type,omitempty"       jsonschema:"Restrict the check to one TeamCity build configuration (a build_type value of a result, LIKE pattern allowed). Use it when a lane mixes configurations with different levels."`
	Window       int    `json:"window,omitempty"           jsonschema:"Builds taken on each side of the reported build, per lane (default 30, max 100)"`
	Days         int    `json:"days,omitempty"             jsonschema:"How many days before and after the reported build to look for those builds (max 365). Omitted: 45, widened once to 180 on the side where the lane of the build holds too few builds"`
	Database     string `json:"database,omitempty"         jsonschema:"Optional database to restrict the scan to"`
	Table        string `json:"table,omitempty"            jsonschema:"Optional table to restrict the scan to"`
}

type sideStats struct {
	Builds   int     `json:"builds"   jsonschema:"Builds on this side of the split"`
	Median   float64 `json:"median"   jsonschema:"The level"`
	MAD      float64 `json:"mad"      jsonschema:"Median absolute deviation: half of the builds lie within median ± mad"`
	Min      float64 `json:"min"`
	Max      float64 `json:"max"`
	From     string  `json:"from"     jsonschema:"Day of the oldest build of this side"`
	To       string  `json:"to"       jsonschema:"Day of the newest build of this side"`
	Machines int     `json:"machines" jsonschema:"Distinct agents that ran these builds; equal to builds for single-use instances"`
}

type shiftStats struct {
	Abs            float64 `json:"abs"                    jsonschema:"Typical difference between an after build and a before build: the median of (after - before) over all pairs of builds (Hodges-Lehmann). Close to the difference of the two medians on smooth data; on discrete or two-level data it is the one to trust"`
	Pct            float64 `json:"pct"                    jsonschema:"The same in percent of the before median"`
	Z              float64 `json:"z"                      jsonschema:"The same in noise units of before, see how_to_read"`
	PairsHigherPct float64 `json:"after_higher_pairs_pct" jsonschema:"Share of (before build, after build) pairs where the after build is higher: 50 no difference, 100 every after build above every before build, 0 every one below"`
}

type persistenceStats struct {
	State        string   `json:"state"                      jsonschema:"persists, fading, returned, or why it cannot be judged"`
	BeyondMedian string   `json:"after_beyond_before_median" jsonschema:"How many builds from the reported one on lie on the shifted side of the before median; about half without a shift"`
	LatestMedian *float64 `json:"latest_median,omitempty"    jsonschema:"Median of the newest builds of the after window"`
	LatestBuilds int      `json:"latest_builds,omitempty"    jsonschema:"How many builds latest_median covers"`
	Spikes       string   `json:"spikes,omitempty"           jsonschema:"Spikes on the shifted side, before and after: builds more than 3 noise units from the before median and beyond its 97.5th percentile (2.5th below)"`
}

type buildRow struct {
	BuildID     uint32   `json:"tc_build_id"`
	Time        string   `json:"generated_time"`
	Value       *float64 `json:"value,omitempty"`
	Machine     string   `json:"machine,omitempty"`
	BuildType   string   `json:"build_type,omitempty"   jsonschema:"TeamCity build configuration; given per row only when the lane holds more than one"`
	FirstCommit string   `json:"first_commit,omitempty" jsonschema:"Oldest commit of the build's stored change list"`
	LastCommit  string   `json:"last_commit,omitempty"  jsonschema:"Newest commit of the build's stored change list: the revision the build ran"`
	Commits     int      `json:"commits,omitempty"      jsonschema:"Length of the stored change list"`
	Mark        string   `json:"mark,omitempty"         jsonschema:"What makes this build special"`
}

type changePointOut struct {
	Position        string       `json:"position"                   jsonschema:"Where the change point lies relative to the reported build"`
	OffsetBuilds    int          `json:"offset_builds"              jsonschema:"0: the reported build is the first build of the new level; negative: the level changed that many builds earlier; positive: later"`
	AmbiguousBuilds int          `json:"ambiguous_builds,omitempty" jsonschema:"Builds between the two bracketing builds that sit at neither level clearly; the change can belong to any of them"`
	LastBefore      buildRow     `json:"last_build_before"          jsonschema:"Last build that is surely at the old level"`
	FirstAfter      buildRow     `json:"first_build_after"          jsonschema:"First build that is surely at the new level"`
	MedianBefore    float64      `json:"median_before"`
	MedianAfter     float64      `json:"median_after"`
	ShiftPct        float64      `json:"shift_pct"`
	Commits         *commitDelta `json:"commits_between,omitempty"  jsonschema:"The commits between the two bracketing builds: the candidates for the cause"`
}

type levelBreakdown struct {
	Name   string  `json:"name"`
	Builds int     `json:"builds"`
	Median float64 `json:"median"`
}

type laneStep struct {
	MachineGroup string            `json:"machine_group"`
	Mode         string            `json:"mode"`
	OS           string            `json:"os,omitempty"`
	ReportedLane bool              `json:"reported_lane"            jsonschema:"True for the lane the reported build ran in"`
	Verdict      string            `json:"verdict"                  jsonschema:"step, step_elsewhere, temporary_shift, possible_shift, more_spikes, no_step or too_few_builds; see how_to_read"`
	SmallShift   bool              `json:"small_shift,omitempty"    jsonschema:"True when the verdict is step or possible_shift and the shift is under 1% of the before level: sure, and small. Whether a change this small matters depends on the metric"`
	Summary      string            `json:"summary"                  jsonschema:"The verdict in words, with the numbers behind it"`
	Before       sideStats         `json:"before"`
	After        sideStats         `json:"after"`
	Shift        *shiftStats       `json:"shift,omitempty"`
	Persistence  *persistenceStats `json:"persistence,omitempty"`
	ChangePoint  *changePointOut   `json:"change_point,omitempty"   jsonschema:"The strongest change point of the window, when it is a clear one"`
	ValuesBefore []float64         `json:"values_before,omitempty"  jsonschema:"The before window, oldest first (reported lane only)"`
	ValuesAfter  []float64         `json:"values_after,omitempty"   jsonschema:"The after window, oldest first, starting with the reported build (reported lane only)"`
	BuildsAround []buildRow        `json:"builds_around,omitempty"  jsonschema:"The builds next to the reported one, oldest first (reported lane only)"`
	BuildTypes   []levelBreakdown  `json:"build_types,omitempty"    jsonschema:"Level per TeamCity build configuration, when the lane holds more than one"`
	MachineLevel []levelBreakdown  `json:"machine_levels,omitempty" jsonschema:"Level per agent, when the lane runs on a few reused agents"`
}

type reportedBuild struct {
	BuildID      uint32   `json:"tc_build_id"`
	Time         string   `json:"generated_time"`
	Value        *float64 `json:"value,omitempty"`
	Machine      string   `json:"machine"`
	MachineGroup string   `json:"machine_group"`
	Mode         string   `json:"mode"`
	BuildType    string   `json:"build_type,omitempty"`
	FirstCommit  string   `json:"first_commit,omitempty"`
	LastCommit   string   `json:"last_commit,omitempty"`
	Commits      int      `json:"commits,omitempty"`
	Percentile   *float64 `json:"percentile_in_before,omitempty" jsonschema:"Share of the before builds of its lane at or below this value, in percent"`
	RobustZ      *float64 `json:"robust_z,omitempty"             jsonschema:"Distance from the before median of its lane, in noise units"`
}

type reportedPair struct {
	Current        reportedBuild  `json:"current"`
	Previous       *reportedBuild `json:"previous,omitempty"`
	Delta          string         `json:"delta,omitempty"           jsonschema:"Previous value, current value and the change in percent"`
	Comparable     string         `json:"comparable,omitempty"      jsonschema:"Whether the two builds ran in the same lane, i.e. whether their difference means anything"`
	CommitsBetween *commitDelta   `json:"commits_between,omitempty" jsonschema:"The commits between the previous and the current build"`
}

type revisionBuild struct {
	BuildID      uint32  `json:"tc_build_id"`
	Time         string  `json:"generated_time"`
	Value        float64 `json:"value"`
	MachineGroup string  `json:"machine_group"`
	Mode         string  `json:"mode"`
	SameLane     bool    `json:"same_lane"      jsonschema:"True when the build ran in the lane of the reported build: only then is its value comparable"`
}

type revisionGroup struct {
	LastCommit     string          `json:"last_commit"`
	Summary        string          `json:"summary"`
	SameLaneBuilds int             `json:"same_lane_builds" jsonschema:"Other builds of this revision in the lane of the build: the comparable ones"`
	Builds         []revisionBuild `json:"builds,omitempty"`
}

type sameRevisionOut struct {
	Current  *revisionGroup `json:"current,omitempty"  jsonschema:"Other builds of the revision of the reported build"`
	Previous *revisionGroup `json:"previous,omitempty" jsonschema:"Other builds of the revision of the previous build"`
}

type checkStepOutput struct {
	Answer       string           `json:"answer"                  jsonschema:"The conclusion in one paragraph"`
	Project      string           `json:"project"`
	MetricName   string           `json:"metric_name"`
	Branch       string           `json:"branch"`
	Source       string           `json:"source"                  jsonschema:"database.table the history was read from"`
	Reported     reportedPair     `json:"reported"                jsonschema:"The reported build, the build it is compared with, and where their values sit in the history before"`
	Lanes        []laneStep       `json:"lanes"                   jsonschema:"One entry per machine group and mode, the lane of the reported build first"`
	SameRevision *sameRevisionOut `json:"same_revision,omitempty" jsonschema:"Builds of the same code as the reported pair: free controls for run-to-run noise"`
	HowToRead    []string         `json:"how_to_read"             jsonschema:"What the numbers and verdicts mean"`
	Notes        []string         `json:"notes,omitempty"         jsonschema:"Read these before drawing conclusions: they name confounds and gaps of this answer"`
}

var checkStepLegend = []string{
	"lanes: one entry per machine group and test mode; values of different lanes are not comparable. before = up to `window` builds of the lane " +
		"before the reported build; after = the reported build and the builds following it; both in generated_time order.",
	"median = the level; mad = median absolute deviation: half of the builds lie within median ± mad. One noise unit = 1.048 × the median " +
		"difference between two before builds, at least the smallest gap between two values.",
	"shift = the median of (after build − before build) over all pairs; not the difference of the medians, which jumps on discrete or " +
		"two-level series. z = shift in noise units; after_higher_pairs_pct = share of (before build, after build) pairs where " +
		"the after build is higher: 50 no difference, 100 every after build above every before build, 0 every one below.",
	"percentile_in_before = share of the before builds at or below the value (100: above all of them); robust_z = its distance from the before " +
		"median in noise units. They tell whether ONE value is unusual, not whether the level moved.",
	"verdict: step = the level moved at the reported build (≥80% of pairs one way, ≥3 standard errors from chance); step_elsewhere = it moved " +
		"inside the window but at another build, see change_point; possible_shift = weaker evidence (≥65%, ≥2 standard errors): not noise, not " +
		"proven; temporary_shift = moved and came back, for at least 5 builds; more_spikes = same level, more spikes (builds beyond 3 noise " +
		"units from the before median and beyond its 97.5th percentile, or 2.5th below); no_step = before and after cannot be told apart; " +
		"too_few_builds = not enough builds. small_shift = a step or possible_shift under 1% of the level: sure, but small.",
	"change_point = the split of the window into an old and a new level that fits best; the cause is in the commits after last_build_before, " +
		"up to first_build_after. ambiguous_builds > 0: the step could not be pinned to one build.",
	"commits: first_commit/last_commit are the ends of the change list TeamCity stored for a build (all VCS roots in one list; last_commit = the " +
		"revision it ran). Commits between an earlier build A and a later build B: `git log A.last_commit..B.last_commit`, after checking both are in " +
		"one repository (`git merge-base --is-ancestor A B`).",
	"same_revision = other builds of this project ending at the same commit; in the same lane their spread is pure run-to-run noise.",
}

const (
	defaultStepDays  = 45
	widerStepDays    = 180 // what the default grows to for a lane that runs rarely
	maxStepDays      = 365
	maxStepLanes     = 5
	stepNearBuilds   = 2 // a change point this close to the reported build cannot be told apart from it
	aroundBuilds     = 4
	revisionDays     = 3
	maxRevisionBuild = 6 // twins listed per revision: the comparable ones first
	maxOtherLaneTwin = 3 // of them, twins of other lanes, which are context only
)

func (s *service) checkStep(ctx context.Context, _ *sdk.CallToolRequest, in checkStepInput) (*sdk.CallToolResult, checkStepOutput, error) {
	fail := failWith[checkStepOutput]
	if in.Project == "" {
		return fail(errors.New("project is required"))
	}
	if in.MetricName == "" {
		return fail(errors.New("metric_name is required"))
	}
	filter := laneFilter{Machine: in.Machine, MachineGroup: in.MachineGroup, Mode: in.Mode, BuildType: in.BuildType}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return fail(err)
	}
	window := min(max(cmp.Or(in.Window, 30), minBeforeBuilds), 100)
	days := min(max(cmp.Or(in.Days, defaultStepDays), 1), maxStepDays)

	current, previous, err := s.locatePair(ctx, tables, in.Project, in.BuildID, in.PrevBuildID)
	if err != nil {
		return fail(err)
	}
	out := checkStepOutput{
		Project: in.Project, MetricName: in.MetricName, Branch: cmp.Or(in.Branch, current.Branch),
		Source: current.Database + "." + current.Table, HowToRead: checkStepLegend, Lanes: []laneStep{},
	}
	if previous == nil && in.PrevBuildID > 0 && in.PrevBuildID != in.BuildID {
		out.Notes = append(out.Notes, fmt.Sprintf("prev_tc_build_id=%d has no run of this project; the build before the reported one in its lane is used instead", in.PrevBuildID))
	}

	seriesTables, err := filter.tables(tablesOf(tables, current.Database, current.Table))
	if err != nil {
		return fail(err)
	}
	query := seriesQuery{
		project: in.Project, metric: in.MetricName, branch: out.Branch, filter: filter,
		window: timeWindow{center: current.Time, daysBefore: days, daysAfter: days},
	}
	if previous != nil {
		// A previous build older than the window still has to be inside it.
		query.window.daysBefore = max(days, daysBetween(previous.Time, current.Time)+1)
	}
	series, err := s.loadStepSeries(ctx, seriesTables, query, current, in.Days == 0)
	if err != nil {
		return fail(err)
	}
	out.Notes = append(out.Notes, series.notes...)
	points := series.points
	judged, skipped := judgeStepLanes(series, current, previous, window)

	var reportedLane *laneJudgement
	if series.hasReported {
		reportedLane = &judged[0]
		if reportedLane.verdict == verdictTooFew && max(series.window.daysBefore, series.window.daysAfter) < maxStepDays {
			out.Notes = append(out.Notes, fmt.Sprintf("the lane of the reported build holds too few builds within %s; if it runs rarely, pass a larger days (max %d)",
				series.window.describe(), maxStepDays))
		}
	} else {
		out.Notes = append(out.Notes, fmt.Sprintf("the reported build %d recorded no %q value matching the filters (it ran on %s); "+
			"every lane is split at its time, %s, and its own value is not positioned", current.BuildID, in.MetricName, current.lane(), current.Time))
	}

	// The build the reported one is compared with: the one named, else its predecessor in the lane.
	var previousPoint *buildPoint
	switch {
	case previous != nil:
		if i := slices.IndexFunc(points, func(p buildPoint) bool { return p.BuildID == previous.BuildID && p.lane() == previous.lane() }); i >= 0 {
			previousPoint = &points[i]
		}
	case reportedLane != nil && reportedLane.split > 0:
		previousPoint = &reportedLane.lane.points[reportedLane.split-1]
	}

	commits, commitNote := s.stepCommits(ctx, current, points, judged, reportedLane, previousPoint)
	if commitNote != "" {
		out.Notes = append(out.Notes, commitNote)
	}

	out.Reported = buildReportedPair(current, previous, previousPoint, reportedLane, judged, commits)
	if note := crossLaneNote(current, previous, previousPoint); note != "" {
		out.Notes = append(out.Notes, note)
	}
	if previousPoint != nil && previousPoint.Time > current.Time {
		out.Notes = append(out.Notes, fmt.Sprintf("prev_tc_build_id=%d ran AFTER tc_build_id=%d: the two ids look swapped. The split is still placed at tc_build_id; "+
			"pass the later build as tc_build_id to check the step there.", previousPoint.BuildID, current.BuildID))
	}
	if reportedLane != nil && previousPoint != nil && previousPoint.lane() == current.lane() {
		if between := reportedLane.split - 1 - reportedLane.lane.indexOf(previousPoint.BuildID); between > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf("%d build(s) of the same lane ran between the reported pair %d and %d; "+
				"the change can belong to any of them — see change_point and builds_around", between, previousPoint.BuildID, current.BuildID))
		}
	}

	for i := range judged {
		if j := &judged[i]; j.shown {
			out.Lanes = append(out.Lanes, renderLane(j, j == reportedLane, current, previousPoint, commits))
		}
	}
	if len(skipped) > 0 {
		out.Notes = append(out.Notes, "lanes not shown (too few builds around the reported build, or beyond the first "+
			strconv.Itoa(maxStepLanes)+"): "+strings.Join(skipped, "; ")+". Pass machine_group and mode to check one of them.")
	}
	if reportedLane != nil {
		out.Notes = append(out.Notes, confoundNotes(reportedLane, current, previousPoint)...)
	}
	out.SameRevision = sameRevision(points, current, out.Reported.Current.Value, previousPoint, commits)
	out.Answer = stepAnswer(out, reportedLane != nil)
	return nil, out, nil
}

// stepSeries is the history a step check reads.
type stepSeries struct {
	points []buildPoint // one per build and lane, oldest first
	lanes  []*lane      // the lane of the reported build first, when that build is among the points
	// hasReported is true when lanes[0] is the lane of the reported build and holds it.
	hasReported bool
	window      timeWindow // the window that was read, after any widening
	notes       []string
}

// loadStepSeries reads the history around the reported build. The default window suits a lane that
// runs daily; with widen, a lane that holds too few builds in it gets a wider one, once. An explicit
// `days` is taken at its word, so its caller passes widen=false.
func (s *service) loadStepSeries(ctx context.Context, tables []tableRef, query seriesQuery, current locatedBuild, widen bool) (stepSeries, error) {
	var series stepSeries
	for {
		points, capped, err := s.fetchSeries(ctx, tables, query)
		if err != nil {
			return stepSeries{}, fmt.Errorf("check_step: %w", err)
		}
		if len(points) == 0 {
			return stepSeries{}, s.noSeriesError(ctx, tables, query)
		}
		lanes := groupLanes(points)
		reportedIdx := slices.IndexFunc(lanes, func(l *lane) bool { return l.laneKey == current.lane() && l.indexOf(current.BuildID) >= 0 })
		series.points, series.lanes, series.hasReported, series.window = points, moveLaneFirst(lanes, reportedIdx), reportedIdx >= 0, query.window

		first := series.lanes[0]
		split := series.splitOf(0, current)
		if wider, note := s.widerWindow(query.window, split, len(first.points)-split); widen && note != "" {
			series.notes = append(series.notes, note)
			query.window, widen = wider, false
			continue
		}
		if capped {
			series.notes = append(series.notes, fmt.Sprintf("the window holds more than %d measurements; the ones nearest to the reported build were used. Narrow it with days, machine_group or mode.", maxSeriesRows))
		}
		return series, nil
	}
}

// splitOf is where lane i is split: at the reported build in its own lane, at its time elsewhere.
func (series stepSeries) splitOf(i int, current locatedBuild) int {
	if i == 0 && series.hasReported {
		return series.lanes[0].indexOf(current.BuildID)
	}
	return series.lanes[i].firstAtOrAfter(current.Time)
}

// judgeStepLanes judges the lanes at the reported build. Only the lanes the answer can use are
// judged: the reported one, the one of the previous build (its before window positions that build),
// and the first maxStepLanes that hold enough builds to have a level on both sides. It returns the
// judged lanes in the order of the series, and the names of the lanes that the answer leaves out.
func judgeStepLanes(series stepSeries, current locatedBuild, previous *locatedBuild, window int) ([]laneJudgement, []string) {
	judged := make([]laneJudgement, 0, min(len(series.lanes), maxStepLanes+1))
	var skipped []string
	shown := 0
	for i, l := range series.lanes {
		reported := i == 0 && series.hasReported
		needed := reported || (previous != nil && l.laneKey == previous.lane())
		full := shown >= maxStepLanes
		name := fmt.Sprintf("%s (%d builds)", l.laneKey, len(l.points))
		if !needed && (full || len(l.points) < minBeforeBuilds+minAfterBuilds) {
			skipped = append(skipped, name)
			continue
		}
		j := judgeLane(l, series.splitOf(i, current), window)
		if j.shown = reported || (!full && j.verdict != verdictTooFew); j.shown {
			shown++
		} else {
			skipped = append(skipped, name)
		}
		judged = append(judged, j)
	}
	return judged, skipped
}

// noSeriesError explains a window without a single measurement of a project whose build exists: the
// lane filters, the metric name or the branch is wrong, and the error says which.
func (s *service) noSeriesError(ctx context.Context, tables []tableRef, q seriesQuery) error {
	msg := fmt.Sprintf("no value of metric_name=%q for project=%q on branch=%q within %s", q.metric, q.project, q.branch, q.window.describe())
	if filters := q.filter.describe(); len(filters) > 0 {
		msg += " with " + strings.Join(filters, ", ")
	}
	msg += "; scanned " + scannedTables(tables) + ". "
	if !q.filter.empty() {
		if lanes, err := s.laneSummary(ctx, tables, q.project, q.metric, q.branch, q.window); err == nil && len(lanes) > 0 {
			return errors.New(msg + "The filters exclude every build; without them the same window holds: " + describeLanes(lanes))
		}
	}
	switch similar := s.similarMetrics(ctx, tables, q.project, q.metric, q.window); {
	case slices.Contains(similar, q.metric):
		msg += fmt.Sprintf("The project does record this metric in the window, so branch=%q or the filters exclude every build of it", q.branch)
	case len(similar) > 0:
		msg += "The metric name must match exactly; metrics of this project with a similar name: " + quoteJoin(similar)
	default:
		msg += "The metric name must match exactly; list the real ones with search_metric_names(project, name_contains=...)"
	}
	return errors.New(msg)
}

// widerWindow widens the default window on the side where the lane of the reported build holds too
// few builds to show a level: `before` builds precede the build, `after` start with it. The side
// after the build is widened only when the window ended in the past: a build of this week has no
// later builds anywhere. The note says what was done; it is empty when the window stays.
func (s *service) widerWindow(w timeWindow, before, after int) (timeWindow, string) {
	wider := w
	if before < minBeforeBuilds {
		wider.daysBefore = max(w.daysBefore, widerStepDays)
	}
	if center, err := time.Parse(stampLayout, w.center); after < minAfterBuilds && err == nil &&
		s.now().Sub(center.AddDate(0, 0, w.daysAfter)) > 24*time.Hour {
		wider.daysAfter = max(w.daysAfter, widerStepDays)
	}
	if wider == w {
		return w, ""
	}
	return wider, fmt.Sprintf("only %d build(s) of the lane before the reported build and %d from it on lie within %s, "+
		"so the window was widened to %s; pass days to set it yourself", before, after, w.describe(), wider.describe())
}

// stampRange is a closed range of generated_time stamps. Stamps of one layout order as text the way
// they order in time, so a membership test parses nothing.
type stampRange struct{ from, to string }

// daysAround is the range of the stamps within `days` days of a stamp; the stamp alone when it is unreadable.
func daysAround(stamp string, days int) stampRange {
	at, err := time.Parse(stampLayout, stamp)
	if err != nil {
		return stampRange{from: stamp, to: stamp}
	}
	return stampRange{from: at.AddDate(0, 0, -days).Format(stampLayout), to: at.AddDate(0, 0, days).Format(stampLayout)}
}

func (r stampRange) holds(stamp string) bool {
	return r.from <= stamp && stamp <= r.to
}

// daysBetween is the whole number of days from one stamp to a later one, 0 when either is unreadable.
func daysBetween(from, to string) int {
	a, errA := time.Parse(stampLayout, from)
	b, errB := time.Parse(stampLayout, to)
	if errA != nil || errB != nil {
		return 0
	}
	return int(math.Abs(b.Sub(a).Hours()) / 24)
}

const (
	verdictStep      = "step"
	verdictElsewhere = "step_elsewhere"
	verdictTemporary = "temporary_shift"
	verdictPossible  = "possible_shift"
	verdictSpikes    = "more_spikes"
	verdictNoStep    = "no_step"
	verdictTooFew    = "too_few_builds"

	persists = "persists"
	fading   = "fading"
	returned = "returned"
)

// laneJudgement is everything the step check derives for one lane.
type laneJudgement struct {
	lane  *lane
	split int // index in lane.points of the first build at or after the reported one
	lo    int // the window is lane.points[lo:hi]
	hi    int

	at sideComparison // before against after, split at the reported build

	// The strongest change point of the window, when it is a clear one: points[changeAt] is the
	// first build of the new level. The builds that bracket it are points[bracketLo] (surely old)
	// and points[bracketHi] (surely new); they are neighbours unless the change point could not be
	// told apart from the reported build, in which case `ambiguous` builds lie between them.
	changeAt             int
	change               sideComparison
	changeClear          bool
	bracketLo, bracketHi int
	ambiguous            int

	persistence  string
	latestMedian float64
	latestBuilds int
	beyond       int     // after builds on the shifted side of the before median
	direction    float64 // +1 when the reported side is higher, -1 when lower

	spikesBefore, spikesAfter int
	// run is the number of consecutive builds, starting at the reported one, that stayed on its
	// side: a pulse that ends inside the after window. 0 when the builds show no such pulse.
	// lateReturn is such a run whose end is too near the end of the window to be a return: the
	// few builds after it are back at the baseline, which a handful of builds cannot prove.
	run, lateReturn int

	verdict string
	shown   bool // the lane is part of the answer
}

func (j *laneJudgement) before() []buildPoint { return j.lane.points[j.lo:j.split] }
func (j *laneJudgement) after() []buildPoint  { return j.lane.points[j.split:j.hi] }

func pointValues(points []buildPoint) []float64 {
	out := make([]float64, len(points))
	for i, p := range points {
		out[i] = p.Value
	}
	return out
}

// judgeLane compares the `window` builds before position split with the `window` builds from it on.
func judgeLane(l *lane, split, window int) laneJudgement {
	j := laneJudgement{lane: l, split: split, lo: max(0, split-window), hi: min(len(l.points), split+window)}
	before, after := pointValues(j.before()), pointValues(j.after())
	j.at = compareSides(before, after)

	j.locateChange(pointValues(l.points[j.lo:j.hi]))

	// The side the reported build moved to: by the level when there is one, else by its own value.
	j.direction = 1
	switch {
	case j.at.shift < 0:
		j.direction = -1
	case j.at.shift == 0 && len(after) > 0 && after[0] < j.at.before.median:
		j.direction = -1
	}
	for _, v := range after {
		if (v-j.at.before.median)*j.direction > 0 {
			j.beyond++
		}
	}
	if len(before) >= minBeforeBuilds {
		j.spikesBefore = countBeyond(before, j.at.before, j.direction)
		j.spikesAfter = countBeyond(after, j.at.before, j.direction)
		if run, confirmed := pulseLength(after, j.at.before, j.direction); confirmed {
			j.run = run
		} else {
			j.lateReturn = run
		}
	}
	j.judgePersistence(before, after)
	j.verdict = j.decide(len(before), len(after))
	return j
}

// locateChange finds the strongest change point of the window and decides whether it is the reported
// build. A best fit a few builds away from a real step at the reported build is common for a step of
// one or two noise units, so the reported build is given up only on evidence: more than
// stepNearBuilds builds lie between the two, and at least 80% of them sit nearer to the level the
// change point puts them on than to the other one. Otherwise the change is placed at the reported
// build and the builds in between are reported as ambiguous.
func (j *laneJudgement) locateChange(window []float64) {
	index, change, ok := strongestChangePoint(window)
	if !ok {
		return
	}
	at := j.split - j.lo
	j.changeAt, j.change, j.changeClear = j.lo+index, change, true
	j.bracketLo, j.bracketHi = j.changeAt-1, j.changeAt
	if index == at || j.at.strength == shiftNone {
		return
	}
	between := window[min(index, at):max(index, at)]
	level, other := medianOf(window[at:]), medianOf(window[:index]) // an earlier change: they are at the new level
	if index > at {
		level, other = medianOf(window[:at]), medianOf(window[index:]) // a later change: still at the old level
	}
	if len(between) > stepNearBuilds && nearerShare(between, level, other) >= 0.8 {
		return
	}
	j.ambiguous = len(between)
	j.bracketLo, j.bracketHi = j.lo+min(index, at)-1, j.lo+max(index, at)
	j.changeAt, j.change = j.split, j.at
}

// Lengths from which consecutive builds on one side of the baseline are a pulse and not chance: three
// spikes in a row, or eight builds in a row beyond the median (1 in 128 for noise).
const (
	pulseSpikes = 3
	pulseBuilds = 8

	// minReturnBuilds is the fewest builds that can show a return to the baseline. A level change
	// at the end of a window cannot be told from a few low builds of the new level: three builds
	// "back" after 27 at a new level were a persistent regression in production.
	minReturnBuilds = 5
)

// pulseLength returns how many builds a pulse starting at the first of the given builds lasted: the
// values left the baseline on the given side for a while and then came back to it. 0 when they did
// not leave it for long enough, or never came back (that is a step, not a pulse). The bool says
// whether the return is confirmed: the builds back at the baseline are at least minReturnBuilds and
// at least half as many as the pulse lasted. Without it the pulse is a step that may have been
// fixed near the end of the window.
func pulseLength(after []float64, baseline distribution, direction float64) (int, bool) {
	spikes, beyond := 0, 0
	limit := baseline.spikeLimit(direction)
	for _, v := range after {
		if (v-limit)*direction <= 0 {
			break
		}
		spikes++
	}
	for _, v := range after {
		if (v-baseline.median)*direction <= 0 {
			break
		}
		beyond++
	}
	run := 0
	switch {
	case spikes >= pulseSpikes:
		run = spikes
	case beyond >= pulseBuilds:
		run = beyond
	}
	back := len(after) - run
	if run == 0 || back < minAfterBuilds {
		return 0, false
	}
	// Back at the baseline: the builds after the pulse sit within one noise unit of it, and kept at
	// most a third of the excursion. A small persistent step fails the second condition.
	left := math.Abs(medianOf(after[run:]) - baseline.median)
	if left > baseline.sigma() || 3*left > math.Abs(medianOf(after[:run])-baseline.median) {
		return 0, false
	}
	return run, back >= max(minReturnBuilds, run/2)
}

// judgePersistence looks at the newest third of the after window: a shift that is still there
// persists, one that is gone has returned. A return takes minReturnBuilds builds to show.
func (j *laneJudgement) judgePersistence(before, after []float64) {
	switch {
	case j.at.strength == shiftNone || j.at.shift == 0:
		j.persistence = "no shift at the reported build to persist"
	case len(after) < 2*minAfterBuilds:
		j.persistence = fmt.Sprintf("unknown: only %d build(s) since the reported one", len(after))
	default:
		j.latestBuilds = min(max(len(after)/3, min(minReturnBuilds, len(after)/2)), 10)
		latest := after[len(after)-j.latestBuilds:]
		j.latestMedian = medianOf(latest)
		switch kept := shiftBetween(before, latest) / j.at.shift; {
		case kept >= 0.5:
			j.persistence = persists
		case kept > 0.25:
			j.persistence = fading
		case j.latestBuilds < minReturnBuilds:
			j.persistence = fmt.Sprintf("unknown: the newest %d build(s) are back near the level before, too few to call a return", j.latestBuilds)
		default:
			j.persistence = returned
		}
	}
}

func (j *laneJudgement) changeOffset() int { return j.changeAt - j.split }

// decide names the verdict of the lane. Too few builds on either side comes first: a clear change
// point elsewhere in the window says nothing about the reported build until that build has a level
// of its own to compare with (the change point is still reported).
func (j *laneJudgement) decide(before, after int) string {
	switch {
	case before < minBeforeBuilds || after < minAfterBuilds:
		return verdictTooFew
	case j.changeClear && j.changeOffset() != 0:
		return verdictElsewhere
	case j.run > 0 && j.persistence != persists, j.at.strength != shiftNone && j.persistence == returned:
		// A shift that persists in the newest builds is no pulse, whatever the builds in between did.
		return verdictTemporary
	case j.at.strength == shiftClear, j.changeClear:
		return verdictStep
	case j.at.strength == shiftPossible:
		return verdictPossible
	case j.spikesAfter >= minAfterBuilds && 5*j.spikesAfter >= after && j.spikesAfter*before >= 3*max(j.spikesBefore, 1)*after:
		return verdictSpikes
	default:
		return verdictNoStep
	}
}

// stepCommits reads the commits the answer shows, in one lookup: both ends of the change list for
// every build that can be a row or a same-revision twin, the full lists for the reported pair and
// for the change point of its lane, which are the only ones compared commit by commit.
func (s *service) stepCommits(ctx context.Context, current locatedBuild, points []buildPoint, judged []laneJudgement, reportedLane *laneJudgement, previous *buildPoint) (commitIndex, string) {
	var shown, compared []buildPoint
	nearCurrent, nearPrevious := daysAround(current.Time, revisionDays), stampRange{}
	if previous != nil {
		nearPrevious = daysAround(previous.Time, revisionDays)
	}
	for _, p := range points {
		if p.BuildID == current.BuildID || nearCurrent.holds(p.Time) || (previous != nil && nearPrevious.holds(p.Time)) {
			shown = append(shown, p)
		}
	}
	for i := range judged {
		if j := &judged[i]; j.changeClear {
			shown = append(shown, j.lane.points[j.bracketLo], j.lane.points[j.bracketHi])
		}
	}
	if j := reportedLane; j != nil {
		shown = append(shown, j.lane.points[max(0, j.split-aroundBuilds):min(len(j.lane.points), j.split+aroundBuilds+1)]...)
		compared = append(compared, j.lane.points[j.split])
		if j.changeClear {
			compared = append(compared, j.lane.points[j.bracketLo], j.lane.points[j.bracketHi])
		}
	}
	if previous != nil {
		compared = append(compared, *previous)
	}
	commits, err := s.fetchCommitsOf(ctx, shown, compared)
	if err != nil {
		return commitIndex{}, fmt.Sprintf("the commit lookup failed (%v): commits and same-revision builds are unknown, not absent", err)
	}
	return commits, ""
}

func newBuildRow(p buildPoint, commits commitIndex, withBuildType bool) buildRow {
	value := p.Value
	row := buildRow{BuildID: p.BuildID, Time: p.Time, Value: &value, Machine: p.Machine}
	if withBuildType {
		row.BuildType = p.BuildType
	}
	if c, ok := commits.ofPoint(p); ok {
		row.FirstCommit, row.LastCommit, row.Commits = c.First, c.Last, c.Count
	}
	return row
}

func deltaBetween(earlier, later buildPoint, commits commitIndex) *commitDelta {
	a, okA := commits.ofPoint(earlier)
	b, okB := commits.ofPoint(later)
	return commitsBetween(a, b, okA, okB)
}

func buildReportedPair(current locatedBuild, previous *locatedBuild, previousPoint *buildPoint, reportedLane *laneJudgement, judged []laneJudgement, commits commitIndex) reportedPair {
	pair := reportedPair{Current: reportedBuild{
		BuildID: current.BuildID, Time: current.Time, Machine: current.Machine, MachineGroup: current.Group,
		Mode: current.Mode, BuildType: current.BuildType,
	}}
	if c, ok := commits.of(current.BuildID, current.InstallerID); ok {
		pair.Current.FirstCommit, pair.Current.LastCommit, pair.Current.Commits = c.First, c.Last, c.Count
	}
	position := func(b *reportedBuild, value float64, baseline distribution) {
		b.Value = &value
		if baseline.n >= minBeforeBuilds {
			percentile, z := roundTo(baseline.percentile(value), 0), roundTo(baseline.robustZ(value), 1)
			b.Percentile, b.RobustZ = &percentile, &z
		}
	}
	var currentPoint *buildPoint
	if reportedLane != nil {
		currentPoint = &reportedLane.lane.points[reportedLane.split]
		position(&pair.Current, currentPoint.Value, reportedLane.at.before)
	}

	switch {
	case previousPoint != nil:
		pair.Previous = &reportedBuild{
			BuildID: previousPoint.BuildID, Time: previousPoint.Time, Machine: previousPoint.Machine,
			MachineGroup: previousPoint.Group, Mode: previousPoint.Mode, BuildType: previousPoint.BuildType,
		}
		// The previous build is positioned in the history of its own lane before the reported build.
		baseline := distribution{}
		for i := range judged {
			if judged[i].lane.laneKey == previousPoint.lane() {
				baseline = judged[i].at.before
			}
		}
		position(pair.Previous, previousPoint.Value, baseline)
	case previous != nil:
		pair.Previous = &reportedBuild{
			BuildID: previous.BuildID, Time: previous.Time, Machine: previous.Machine,
			MachineGroup: previous.Group, Mode: previous.Mode, BuildType: previous.BuildType,
		}
	}
	if pair.Previous == nil {
		return pair
	}
	if c, ok := commits.of(pair.Previous.BuildID, installerOf(previous, previousPoint)); ok {
		pair.Previous.FirstCommit, pair.Previous.LastCommit, pair.Previous.Commits = c.First, c.Last, c.Count
	}
	if pair.Previous.MachineGroup == current.Group && pair.Previous.Mode == current.Mode {
		pair.Comparable = "yes: both builds ran in the same lane (" + current.lane().String() + ")"
	} else {
		pair.Comparable = fmt.Sprintf("NO: the current build ran on %s / %s, the previous one on %s / %s",
			cmp.Or(current.Group, "unknown machine"), current.Mode, cmp.Or(pair.Previous.MachineGroup, "unknown machine"), pair.Previous.Mode)
	}
	if currentPoint != nil && previousPoint != nil {
		pair.Delta = fmt.Sprintf("%s → %s (%s)", num(previousPoint.Value), num(currentPoint.Value), pct(currentPoint.Value-previousPoint.Value, previousPoint.Value))
		pair.CommitsBetween = deltaBetween(*previousPoint, *currentPoint, commits)
	}
	return pair
}

func installerOf(located *locatedBuild, point *buildPoint) uint32 {
	switch {
	case point != nil:
		return point.InstallerID
	case located != nil:
		return located.InstallerID
	}
	return 0
}

func crossLaneNote(current locatedBuild, previous *locatedBuild, previousPoint *buildPoint) string {
	var lane laneKey
	var id uint32
	switch {
	case previousPoint != nil:
		lane, id = previousPoint.lane(), previousPoint.BuildID
	case previous != nil:
		lane, id = previous.lane(), previous.BuildID
	default:
		return ""
	}
	if lane == current.lane() {
		return ""
	}
	return fmt.Sprintf("NOT COMPARABLE PAIR: the reported build %d ran on %s, the previous build %d on %s. Their difference mixes the two lanes "+
		"with any code change and proves nothing by itself; judge each lane by its own before/after below.", current.BuildID, current.lane(), id, lane)
}

func newSideStats(points []buildPoint, d distribution) sideStats {
	s := sideStats{Builds: d.n, Median: roundStat(d.median), MAD: roundStat(d.mad), Min: d.min, Max: d.max}
	if len(points) > 0 {
		s.From, s.To = dayOf(points[0].Time), dayOf(points[len(points)-1].Time)
	}
	machines := make(map[string]struct{}, len(points))
	for _, p := range points {
		machines[p.Machine] = struct{}{}
	}
	s.Machines = len(machines)
	return s
}

func renderLane(j *laneJudgement, reported bool, current locatedBuild, previous *buildPoint, commits commitIndex) laneStep {
	out := laneStep{
		MachineGroup: j.lane.Group, Mode: j.lane.Mode, ReportedLane: reported, Verdict: j.verdict,
		SmallShift: (j.verdict == verdictStep || j.verdict == verdictPossible) && j.at.small(),
		Before:     newSideStats(j.before(), j.at.before), After: newSideStats(j.after(), j.at.after),
	}
	if len(j.lane.points) > 0 {
		out.OS = machineOS(j.lane.points[0].Machine, j.lane.Group)
	}
	if j.at.before.n > 0 && j.at.after.n > 0 {
		out.Shift = &shiftStats{
			Abs: roundStat(j.at.shift), Pct: roundTo(j.at.shiftPct(), 1), Z: roundTo(j.at.shiftZ(), 1),
			PairsHigherPct: roundTo(100*j.at.sep, 0),
		}
	}
	// The other lanes are context: their verdict, levels and change point, without the detail.
	if out.Shift != nil && reported {
		out.Persistence = &persistenceStats{
			State:        j.persistence,
			BeyondMedian: fmt.Sprintf("%d of %d %s", j.beyond, j.at.after.n, sideWord(j.direction)),
			Spikes: fmt.Sprintf("spikes %s: %d of %d before, %d of %d after",
				sideWord(j.direction), j.spikesBefore, j.at.before.n, j.spikesAfter, j.at.after.n),
		}
		if j.latestBuilds > 0 {
			latest := roundStat(j.latestMedian)
			out.Persistence.LatestMedian, out.Persistence.LatestBuilds = &latest, j.latestBuilds
		}
	}
	// Levels per configuration and per agent come from the before window: after a step the window
	// as a whole has two levels, and any split of it would look like a difference.
	buildTypes := breakdown(j.before(), func(p buildPoint) string { return p.BuildType })
	mixedTypes := slices.ContainsFunc(j.lane.points[j.lo:j.hi], func(p buildPoint) bool { return p.BuildType != j.lane.points[j.lo].BuildType })
	if j.changeClear {
		lastBefore, firstAfter := j.lane.points[j.bracketLo], j.lane.points[j.bracketHi]
		out.ChangePoint = &changePointOut{
			Position: changePosition(j.changeOffset(), j.ambiguous), OffsetBuilds: j.changeOffset(), AmbiguousBuilds: j.ambiguous,
			LastBefore: newBuildRow(lastBefore, commits, mixedTypes), FirstAfter: newBuildRow(firstAfter, commits, mixedTypes),
			MedianBefore: roundStat(j.change.before.median), MedianAfter: roundStat(j.change.after.median),
			ShiftPct: roundTo(j.change.shiftPct(), 1),
		}
		if reported {
			out.ChangePoint.Commits = deltaBetween(lastBefore, firstAfter, commits)
		} else {
			for _, row := range []*buildRow{&out.ChangePoint.LastBefore, &out.ChangePoint.FirstAfter} {
				row.Machine, row.BuildType, row.FirstCommit, row.Commits = "", "", "", 0
			}
		}
	}
	if reported {
		out.ValuesBefore, out.ValuesAfter = pointValues(j.before()), pointValues(j.after())
		for i := max(j.lo, j.split-aroundBuilds); i < min(j.hi, j.split+aroundBuilds+1); i++ {
			row := newBuildRow(j.lane.points[i], commits, mixedTypes)
			switch {
			case j.lane.points[i].BuildID == current.BuildID:
				row.Mark = "reported build"
			case previous != nil && j.lane.points[i].BuildID == previous.BuildID:
				row.Mark = "previous build of the reported pair"
			}
			out.BuildsAround = append(out.BuildsAround, row)
		}
		if len(buildTypes) > 1 {
			out.BuildTypes = buildTypes
		}
		if machines := breakdown(j.before(), func(p buildPoint) string { return p.Machine }); reusedMachines(machines, len(j.before())) {
			out.MachineLevel = machines[:min(len(machines), 6)]
		}
	}
	out.Summary = laneSummaryText(j, out)
	return out
}

// reusedMachines is true when a lane runs on a few agents that each take many builds, as opposed to
// single-use instances: only then does "which machine" explain a level.
func reusedMachines(machines []levelBreakdown, builds int) bool {
	return len(machines) > 1 && 3*len(machines) <= builds
}

// breakdown gives the level of the points per value of one of their properties, largest group first.
func breakdown(points []buildPoint, property func(buildPoint) string) []levelBreakdown {
	values := make(map[string][]float64)
	var names []string
	for _, p := range points {
		name := property(p)
		if _, ok := values[name]; !ok {
			names = append(names, name)
		}
		values[name] = append(values[name], p.Value)
	}
	out := make([]levelBreakdown, 0, len(names))
	for _, name := range names {
		out = append(out, levelBreakdown{Name: name, Builds: len(values[name]), Median: roundStat(medianOf(values[name]))})
	}
	slices.SortStableFunc(out, func(a, b levelBreakdown) int { return cmp.Compare(b.Builds, a.Builds) })
	return out
}

func sideWord(direction float64) string {
	if direction < 0 {
		return "below"
	}
	return "above"
}

// spikeWords names the spikes of one side as the summaries count them.
func spikeWords(direction float64) string {
	percentile := 100 * (1 - spikeTail)
	if direction < 0 {
		percentile = 100 * spikeTail
	}
	return fmt.Sprintf("more than %g noise units %s the before median and %s its %gth percentile", spikeThreshold, sideWord(direction), sideWord(direction), percentile)
}

func changePosition(offset, ambiguous int) string {
	switch {
	case ambiguous > 0:
		return fmt.Sprintf("at the reported build, to within %d build(s): the best fit lies %d build(s) away from it, but the builds in between "+
			"do not clearly sit at either level, so the change belongs to one of the builds from last_build_before (excluded) to first_build_after", ambiguous, ambiguous)
	case offset == 0:
		return "at the reported build: it is the first build of the new level"
	case offset < 0:
		return fmt.Sprintf("%d build(s) BEFORE the reported build: the level had already changed when it ran", -offset)
	default:
		return fmt.Sprintf("%d build(s) AFTER the reported build: the reported build still ran at the old level", offset)
	}
}

// num prints a measurement or a statistic without noise digits.
func num(v float64) string {
	return strconv.FormatFloat(roundStat(v), 'f', -1, 64)
}

// pct prints a change relative to a base as a signed percentage.
func pct(change, base float64) string {
	if base == 0 {
		return "n/a %"
	}
	return fmt.Sprintf("%+.1f%%", 100*change/math.Abs(base))
}

func laneSummaryText(j *laneJudgement, out laneStep) string {
	b, a := j.at.before, j.at.after
	levels := fmt.Sprintf("median %s → %s (shift %s) over %d builds before and %d after", num(b.median), num(a.median), pct(j.at.shift, b.median), b.n, a.n)
	// A return that the end of the window cannot confirm stays a step, with the doubt spelled out.
	late := ""
	if j.lateReturn > 0 && j.split+j.lateReturn < j.hi {
		back := j.lane.points[j.split+j.lateReturn]
		late = fmt.Sprintf(" POSSIBLY FIXED near the end of the window: the newest %d build(s), from build %d (%s) on, are back near the before median; "+
			"that is too few to call a return after %d build(s) away from it — check again when more builds exist.",
			j.hi-j.split-j.lateReturn, back.BuildID, back.Time, j.lateReturn)
	}
	small := ""
	if out.SmallShift {
		small = fmt.Sprintf(", clear but small (%s of the level: decide by the metric whether that matters)", strings.TrimPrefix(pct(math.Abs(j.at.shift), b.median), "+"))
		if j.verdict == verdictPossible {
			small = strings.Replace(small, "clear but small", "and small", 1)
		}
	}
	noise := fmt.Sprintf("noise unit %s (%s of the level)", num(b.sigma()), strings.TrimPrefix(pct(b.sigma(), b.median), "+"))
	pairs := fmt.Sprintf("an after build is higher than a before build in %.0f%% of pairs", 100*j.at.sep)
	change := ""
	if out.ChangePoint != nil {
		change = fmt.Sprintf(" Strongest change point %s, between builds %d and %d (median %s → %s).",
			out.ChangePoint.Position, out.ChangePoint.LastBefore.BuildID, out.ChangePoint.FirstAfter.BuildID,
			num(j.change.before.median), num(j.change.after.median))
	}
	switch j.verdict {
	case verdictStep:
		return fmt.Sprintf("STEP%s: %s; %s, %s; %d of %d builds from the reported one on are %s the before median; persistence: %s.%s%s",
			small, levels, noise, pairs, j.beyond, a.n, sideWord(j.direction), j.persistence, change, late)
	case verdictElsewhere:
		return fmt.Sprintf("STEP, BUT NOT AT THE REPORTED BUILD: %s.%s The commits of the reported build are not the cause of this level change; "+
			"look between the two bracketing builds.", levels, change)
	case verdictTemporary:
		if j.run > 0 {
			back := j.lane.points[j.split+j.run]
			return fmt.Sprintf("TEMPORARY: %d consecutive build(s) from the reported one stayed %s the before median %s (their median %s), "+
				"then the values came back at build %d (%s) — look for a revert or a fix there; %s.",
				j.run, sideWord(j.direction), num(b.median), num(medianOf(pointValues(j.after()[:j.run]))), back.BuildID, back.Time, levels)
		}
		return fmt.Sprintf("TEMPORARY: the values moved at the reported build and came back: %s, but the newest %d builds have median %s, "+
			"back near the level before — look for a revert or a fix inside the after window.%s", levels, j.latestBuilds, num(j.latestMedian), change)
	case verdictPossible:
		return fmt.Sprintf("POSSIBLE SHIFT, weak evidence%s: %s; %s, %s; persistence: %s. Not noise and not proven: "+
			"more builds, same-revision builds or sibling tests are needed to decide.%s%s", small, levels, noise, pairs, j.persistence, change, late)
	case verdictSpikes:
		return fmt.Sprintf("MORE SPIKES, same level: %s, but builds %s went from %d of %d to %d of %d.",
			levels, spikeWords(j.direction), j.spikesBefore, b.n, j.spikesAfter, a.n)
	case verdictTooFew:
		return strings.TrimSpace(fmt.Sprintf("TOO FEW BUILDS to judge a level: %d before and %d from the reported build on (at least %d and %d are needed).%s",
			b.n, a.n, minBeforeBuilds, minAfterBuilds, change))
	default:
		return fmt.Sprintf("NO STEP, within noise: %s; %s, %s; before range %s..%s, after range %s..%s.",
			levels, noise, pairs, num(b.min), num(b.max), num(a.min), num(a.max))
	}
}

// confoundNotes names what makes the lane of the reported build less comparable than it looks.
func confoundNotes(j *laneJudgement, current locatedBuild, previous *buildPoint) []string {
	var notes []string
	window := j.before()
	sigma := j.at.before.sigma()
	differ := func(levels []levelBreakdown) (levelBreakdown, levelBreakdown, bool) {
		for _, a := range levels {
			for _, b := range levels {
				if a.Builds >= minAfterBuilds && b.Builds >= minAfterBuilds && a.Median-b.Median > 2*sigma {
					return a, b, true
				}
			}
		}
		return levelBreakdown{}, levelBreakdown{}, false
	}
	if types := breakdown(window, func(p buildPoint) string { return p.BuildType }); len(types) > 1 {
		if a, b, ok := differ(types); ok {
			notes = append(notes, fmt.Sprintf("MIXED BUILD CONFIGURATIONS: this lane holds builds of %d TeamCity configurations with different levels "+
				"before the reported build (%q median %s over %d builds, %q median %s over %d builds). The reported build is %q: re-run with build_type set to it for a clean baseline.",
				len(types), a.Name, num(a.Median), a.Builds, b.Name, num(b.Median), b.Builds, current.BuildType))
		}
	}
	if machines := breakdown(window, func(p buildPoint) string { return p.Machine }); reusedMachines(machines, len(window)) {
		if a, b, ok := differ(machines); ok {
			note := fmt.Sprintf("MACHINES DIFFER: this lane runs on %d reused agents whose own levels differ before the reported build (%s median %s over %d builds, %s median %s over %d builds).",
				len(machines), a.Name, num(a.Median), a.Builds, b.Name, num(b.Median), b.Builds)
			if previous != nil && previous.Machine != current.Machine {
				note += fmt.Sprintf(" The reported pair ran on two of them (%s, then %s).", previous.Machine, current.Machine)
			}
			notes = append(notes, note+fmt.Sprintf(" Re-run with machine=%q to judge the step on one agent.", current.Machine))
		}
	}
	return notes
}

// sameRevision lists the other builds that ran the code of the reported pair. value is the reported
// value of each build, nil when it is unknown. points holds one measurement per build and lane (see
// fetchSeries), so a build that reported the metric several times counts as one twin.
func sameRevision(points []buildPoint, current locatedBuild, currentValue *float64, previous *buildPoint, commits commitIndex) *sameRevisionOut {
	group := func(buildID, installerID uint32, lane laneKey, what string, value *float64) *revisionGroup {
		own, ok := commits.of(buildID, installerID)
		if !ok {
			return nil
		}
		g := &revisionGroup{LastCommit: own.Last}
		var sameLane []float64
		total := 0
		for _, p := range points {
			c, known := commits.ofPoint(p)
			if p.BuildID == buildID || !known || c.Last != own.Last {
				continue
			}
			total++
			if p.lane() == lane {
				sameLane = append(sameLane, p.Value)
			}
			g.Builds = append(g.Builds, revisionBuild{BuildID: p.BuildID, Time: p.Time, Value: p.Value, MachineGroup: p.Group, Mode: p.Mode, SameLane: p.lane() == lane})
		}
		// The comparable twins first; the list is cut, the counts in the summary are not.
		slices.SortStableFunc(g.Builds, func(a, b revisionBuild) int {
			switch {
			case a.SameLane == b.SameLane:
				return 0
			case a.SameLane:
				return -1
			}
			return 1
		})
		g.SameLaneBuilds = len(sameLane)
		keep := min(len(sameLane), maxRevisionBuild)
		keep += min(len(g.Builds)-len(sameLane), maxOtherLaneTwin, maxRevisionBuild-keep)
		g.Builds = g.Builds[:keep]
		switch {
		case total == 0:
			g.Summary = fmt.Sprintf("no other build of this project within %d days ends at the commit of the %s build", revisionDays, what)
		case len(sameLane) == 0:
			g.Summary = fmt.Sprintf("%d other build(s) of the %s build's revision, none in its lane: they ran the same code on other machines or modes, so their values are not comparable",
				total, what)
		default:
			d := describe(sameLane)
			g.Summary = fmt.Sprintf("%d other build(s) of the %s build's revision in its lane measured %s..%s (median %s): the same code, so this spread is run-to-run noise",
				len(sameLane), what, num(d.min), num(d.max), num(d.median))
			if value != nil {
				where := "inside"
				if *value < d.min || *value > d.max {
					where = "outside"
				}
				g.Summary += fmt.Sprintf("; the %s value %s is %s it", what, num(*value), where)
			}
		}
		return g
	}
	out := &sameRevisionOut{Current: group(current.BuildID, current.InstallerID, current.lane(), "reported", currentValue)}
	if previous != nil {
		out.Previous = group(previous.BuildID, previous.InstallerID, previous.lane(), "previous", &previous.Value)
	}
	if out.Current == nil && out.Previous == nil {
		return nil
	}
	return out
}

// singleValueWord says how unusual one build is, in the terms a reader would otherwise derive from z.
func singleValueWord(z float64) string {
	switch a := math.Abs(z); {
	case a < 2:
		return "an ordinary value for this lane"
	case a < spikeThreshold:
		return "at the edge of the usual range"
	default:
		return "outside the usual range, which one build alone does not make a level shift"
	}
}

// stepAnswer condenses the lanes into the paragraph a reader acts on.
func stepAnswer(out checkStepOutput, hasReportedLane bool) string {
	if len(out.Lanes) == 0 {
		return "No lane has enough builds around the reported build to judge a step; see notes."
	}
	var sb strings.Builder
	first := out.Lanes[0]
	if hasReportedLane {
		fmt.Fprintf(&sb, "Lane of the reported build (%s / %s): %s", first.MachineGroup, first.Mode, first.Summary)
		if cur := out.Reported.Current; cur.Percentile != nil && cur.Value != nil {
			fmt.Fprintf(&sb, " The reported value %s is at percentile %.0f of the builds before (robust z %+.1f: %s)",
				num(*cur.Value), *cur.Percentile, *cur.RobustZ, singleValueWord(*cur.RobustZ))
			if prev := out.Reported.Previous; prev != nil && prev.Percentile != nil && prev.Value != nil && !strings.HasPrefix(out.Reported.Comparable, "NO") {
				fmt.Fprintf(&sb, ", the previous value %s at percentile %.0f (robust z %+.1f)", num(*prev.Value), *prev.Percentile, *prev.RobustZ)
			}
			sb.WriteString(".")
		}
	} else {
		fmt.Fprintf(&sb, "The reported build is not in the lanes checked. Largest lane (%s / %s): %s", first.MachineGroup, first.Mode, first.Summary)
	}
	if strings.HasPrefix(out.Reported.Comparable, "NO") {
		sb.WriteString(" The reported pair itself is not comparable: " + strings.TrimPrefix(out.Reported.Comparable, "NO: ") + ".")
	}
	if rev := out.SameRevision; rev != nil && rev.Current != nil && rev.Current.SameLaneBuilds > 0 {
		sb.WriteString(" Same-revision control: " + rev.Current.Summary + ".")
	}
	var others []string
	for _, l := range out.Lanes[1:] {
		line := fmt.Sprintf("%s / %s: %s", l.MachineGroup, l.Mode, l.Verdict)
		if l.SmallShift {
			line += ", small"
		}
		if l.Shift != nil {
			line += fmt.Sprintf(" (median %s → %s, shift %+.1f%%)", num(l.Before.Median), num(l.After.Median), l.Shift.Pct)
		}
		others = append(others, line)
	}
	if len(others) > 0 {
		sb.WriteString(" Other lanes at the same time — " + strings.Join(others, "; ") + ".")
	}
	return sb.String()
}
