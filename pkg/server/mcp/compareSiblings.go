package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const compareSiblingsDescription = "Sibling controls for a reported change: the same metric for the other projects (tests) that ran in the same " +
	"TeamCity build as the reported one — or for a family given by project_pattern — on the same machine group and mode, each with its median " +
	"before and after the reported build and whether it moved, judged by the rank statistics of check_step. Use it after check_step to tell what the change is specific to: " +
	"only the reported test moved → something specific to that test; all siblings moved together → a cause they share (a common code path, " +
	"the test harness, the JDK or OS image of the pool, the machines). Pass project, metric_name and tc_build_id; prev_tc_build_id adds the " +
	"values of the reported pair for every sibling that ran in both builds. One call replaces a search_metric_values call per sibling."

type compareSiblingsInput struct {
	Project        string `json:"project"                    jsonschema:"The reported project, exact match"`
	MetricName     string `json:"metric_name"                jsonschema:"Metric name, exact match; siblings are the projects that record the same metric"`
	BuildID        int64  `json:"tc_build_id"                jsonschema:"TeamCity build id of the reported change"`
	PrevBuildID    int64  `json:"prev_tc_build_id,omitempty" jsonschema:"TeamCity build id it was compared with; adds each sibling's value in both builds"`
	ProjectPattern string `json:"project_pattern,omitempty"  jsonschema:"SQL LIKE pattern naming the family, e.g. 'intellij_commit/findUsages/%'. Omitted: the projects of the same TeamCity build, or the projects under the same path when the build holds only this one."`
	Days           int    `json:"days,omitempty"             jsonschema:"Days of history taken before and after the reported build for the medians (default 14, max 90)"`
	Limit          int    `json:"limit,omitempty"            jsonschema:"Max siblings returned, the ones that moved most first (default 25, max 100)"`
	Database       string `json:"database,omitempty"         jsonschema:"Optional database to restrict the scan to"`
	Table          string `json:"table,omitempty"            jsonschema:"Optional table to restrict the scan to"`
}

type siblingRow struct {
	Project      string   `json:"project"`
	Moved        string   `json:"moved"                      jsonschema:"up, down, possibly_up, possibly_down, flat, or too_few_builds; see how_to_read"`
	BuildsBefore int      `json:"builds_before"              jsonschema:"Builds compared before the reported build (at most 30, the nearest ones)"`
	MedianBefore float64  `json:"median_before"`
	BuildsAfter  int      `json:"builds_after"               jsonschema:"Builds compared from the reported build on (at most 30, the nearest ones)"`
	MedianAfter  float64  `json:"median_after"`
	ShiftPct     float64  `json:"shift_pct"                  jsonschema:"Typical difference between an after build and a before build (the median over all pairs), in percent of the before median"`
	NoisePct     float64  `json:"noise_pct"                  jsonschema:"Noise unit of the before builds (the typical deviation of one build from their median) in percent of that median"`
	PairsHigher  float64  `json:"after_higher_pairs_pct"     jsonschema:"Share of (before build, after build) pairs where the after build is higher: 50 no difference, 100 every after build above every before build, 0 every one below"`
	ValuePrev    *float64 `json:"value_prev_build,omitempty" jsonschema:"Its value in prev_tc_build_id, when it ran there"`
	ValueCurrent *float64 `json:"value_curr_build,omitempty" jsonschema:"Its value in tc_build_id, when it ran there"`
	PairDeltaPct *float64 `json:"pair_delta_pct,omitempty"   jsonschema:"Change between the two builds in percent; one pair, so noisy by nature"`
}

type compareSiblingsOutput struct {
	Answer       string       `json:"answer"             jsonschema:"The conclusion in one paragraph"`
	Project      string       `json:"project"`
	MetricName   string       `json:"metric_name"`
	Branch       string       `json:"branch"`
	Source       string       `json:"source"             jsonschema:"database.table the siblings were read from"`
	MachineGroup string       `json:"machine_group"      jsonschema:"Machine group of the reported build; every sibling is measured on it"`
	Mode         string       `json:"mode"`
	Family       string       `json:"family"             jsonschema:"How the siblings were chosen"`
	Reported     *siblingRow  `json:"reported,omitempty" jsonschema:"The reported project itself, for comparison"`
	Siblings     []siblingRow `json:"siblings"           jsonschema:"The other projects, the ones that moved most first"`
	Count        int          `json:"count"              jsonschema:"Siblings found; more than listed when limit cut the list"`
	HowToRead    []string     `json:"how_to_read"`
	Notes        []string     `json:"notes,omitempty"    jsonschema:"Read these before drawing conclusions: they say what was cut or could not be resolved"`
}

var compareSiblingsLegend = []string{
	"before/after: the builds of that project on the same machine group and mode, within `days` days, generated before / from its own run in " +
		"tc_build_id on — or from the time of the reported run, when it did not run in that build. The split is by generated_time, as in " +
		"check_step, not by build id; at most 30 builds are taken on each side, the nearest ones, one value per build.",
	"moved: the verdict of check_step on those two sides. up or down = a clear shift (an after build beats a before build in ≥80% of the pairs, " +
		"or loses in ≥80%, ≥3 standard errors from chance); possibly_up or possibly_down = weaker evidence (≥65%, ≥2 standard errors); flat = " +
		"the two sides cannot be told apart; too_few_builds with fewer than 5 builds before or 3 after. A before median of 0 leaves shift_pct " +
		"and noise_pct at 0; moved does not depend on them.",
	"Siblings that move together share the cause, whatever it is: a common code path, the harness, the image or the machines of the pool. " +
		"Flat siblings speak against every pool-wide and platform-wide cause alike and for something specific to the reported test — as far " +
		"as their builds go: a flat sibling with a handful of builds, or a noise_pct above the shift of the reported test, could not have shown it.",
}

const (
	movedUp           = "up"
	movedDown         = "down"
	movedPossiblyUp   = "possibly_up"
	movedPossiblyDown = "possibly_down"
	movedFlat         = "flat"
	movedTooFew       = "too_few_builds"

	// siblingWindow is how many builds a sibling is compared over on each side, the default window of check_step.
	siblingWindow = 30
)

// movedBy names the move of a sibling by the comparison of its two sides.
func movedBy(c sideComparison) string {
	switch {
	case c.before.n < minBeforeBuilds || c.after.n < minAfterBuilds:
		return movedTooFew
	case c.strength == shiftClear && c.sep > 0.5:
		return movedUp
	case c.strength == shiftClear:
		return movedDown
	case c.strength == shiftPossible && c.sep > 0.5:
		return movedPossiblyUp
	case c.strength == shiftPossible:
		return movedPossiblyDown
	default:
		return movedFlat
	}
}

func (s *service) compareSiblings(ctx context.Context, _ *sdk.CallToolRequest, in compareSiblingsInput) (*sdk.CallToolResult, compareSiblingsOutput, error) {
	fail := failWith[compareSiblingsOutput]
	switch {
	case in.Project == "":
		return fail(errors.New("project is required"))
	case in.MetricName == "":
		return fail(errors.New("metric_name is required"))
	}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return fail(err)
	}
	days := min(max(cmp.Or(in.Days, 14), 1), 90)
	limit := min(max(cmp.Or(in.Limit, 25), 1), 100)

	current, err := s.locateBuild(ctx, tables, in.Project, in.BuildID)
	if err != nil {
		return fail(err)
	}
	table := tablesOf(tables, current.Database, current.Table)[0]
	out := compareSiblingsOutput{
		Project: in.Project, MetricName: in.MetricName, Branch: current.Branch, Source: current.Database + "." + current.Table,
		MachineGroup: current.Group, Mode: current.Mode, HowToRead: compareSiblingsLegend, Siblings: []siblingRow{},
	}
	prevID := int64(0)
	if in.PrevBuildID > 0 && in.PrevBuildID != in.BuildID {
		prevID = in.PrevBuildID
	}

	pattern := in.ProjectPattern
	out.Family = fmt.Sprintf("projects matching project_pattern=%q", pattern)
	if pattern == "" {
		out.Family = fmt.Sprintf("projects that ran in TeamCity build %d", current.BuildID)
	}
	rows, err := s.querySiblings(ctx, table, in.MetricName, current, prevID, pattern, days)
	if err != nil {
		return fail(fmt.Errorf("compare_siblings: %w", err))
	}
	if folder, _, nested := strings.CutLast(in.Project, "/"); pattern == "" && nested && !slices.ContainsFunc(rows, func(r siblingRow) bool { return r.Project != in.Project }) {
		// The build ran this project alone: fall back to the tests next to it by name.
		pattern = likeEscape(folder) + "/%"
		out.Family = fmt.Sprintf("projects named %s/...: build %d ran no other project with this metric, so the family is taken by name", folder, current.BuildID)
		if rows, err = s.querySiblings(ctx, table, in.MetricName, current, prevID, pattern, days); err != nil {
			return fail(fmt.Errorf("compare_siblings: %w", err))
		}
	}

	for i := range rows {
		if rows[i].Project == in.Project {
			out.Reported = &rows[i]
			continue
		}
		out.Siblings = append(out.Siblings, rows[i])
	}
	out.Count = len(out.Siblings)
	slices.SortStableFunc(out.Siblings, func(a, b siblingRow) int {
		return cmp.Or(cmp.Compare(movedRank(a.Moved), movedRank(b.Moved)), cmp.Compare(math.Abs(b.ShiftPct), math.Abs(a.ShiftPct)))
	})
	if out.Count > limit {
		out.Notes = append(out.Notes, fmt.Sprintf("TRUNCATED: %d of %d siblings are listed, the ones that moved most first; the counts in `answer` cover all of them. "+
			"Raise limit or narrow project_pattern to see the rest.", limit, out.Count))
	}
	out.Answer = siblingsAnswer(out)
	out.Siblings = out.Siblings[:min(limit, len(out.Siblings))]
	if out.Count == 0 {
		out.Notes = append(out.Notes, "no sibling was found: pass project_pattern with a LIKE pattern of related tests (list them with list_projects(project_contains=...)), "+
			"or check with search_metric_names that they record this metric under the same name")
	}
	return nil, out, nil
}

func movedRank(moved string) int {
	switch moved {
	case movedUp, movedDown:
		return 0
	case movedPossiblyUp, movedPossiblyDown:
		return 1
	case movedFlat:
		return 2
	default:
		return 3
	}
}

// likeEscape makes a literal usable inside a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// querySiblings reads, per project of the family, the metric before and after the reported build on
// its machine group and mode, and judges the two sides as check_step does. An empty pattern takes the
// projects that ran in the reported build.
//
// A sibling is split where the reported project is: at its own run in the reported build, else at the
// time of the reported run. The split is by generated_time, not by build id: a rerun, or a build that
// was queued early and finished late, has an id that does not say when it ran.
func (s *service) querySiblings(ctx context.Context, table tableRef, metric string, current locatedBuild, prevID int64, pattern string, days int) ([]siblingRow, error) {
	window := timeWindow{center: current.Time, daysBefore: days, daysAfter: days}
	filter := laneFilter{MachineGroup: current.Group}
	if table.HasMode {
		filter.Mode = current.Mode
	}
	var sb strings.Builder
	// Build ids and the window size are numbers from validated input, so they are written into the
	// query; everything else is bound. Innermost: the measurements, `has` dropping the reports
	// without the metric before the join expands their measures. Then one point per build, as a
	// build that reported the metric twice weighs the same as any other. Then, per project, the
	// points oldest first and the time to split them at. Outermost: the builds nearest to the split.
	fmt.Fprintf(&sb, "select project_name, "+
		"arrayMap(p -> p.3, arraySlice(arrayFilter(p -> p.1 < split_time, points), -%[3]d)) as values_before, "+
		"arrayMap(p -> p.3, arraySlice(arrayFilter(p -> p.1 >= split_time, points), 1, %[3]d)) as values_after, "+
		"in_current, value_current, in_previous, value_previous "+
		"from (select project_name, arraySort(groupArray((gen_time, build_id, value))) as points, "+
		"if(countIf(build_id = %[1]d) > 0, minIf(gen_time, build_id = %[1]d), toDateTime(?)) as split_time, "+
		"toUInt8(countIf(build_id = %[1]d) > 0) as in_current, maxIf(value, build_id = %[1]d) as value_current, "+
		"toUInt8(countIf(build_id = %[2]d) > 0) as in_previous, maxIf(value, build_id = %[2]d) as value_previous "+
		"from (select project_name, build_id, min(t) as gen_time, argMin(v, t) as value "+
		"from (select toString(project) as project_name, generated_time as t, tc_build_id as build_id, toFloat64(m_value) as v "+
		"from %[4]s.%[5]s array join `measures.name` as m_name, `measures.value` as m_value "+
		"where has(`measures.name`, ?) and m_name = ? and branch = ?",
		current.BuildID, prevID, siblingWindow, table.Database, table.Table)
	args := []any{current.Time, metric, metric, current.Branch}
	if pattern != "" {
		sb.WriteString(" and project like ?")
		args = append(args, pattern)
	} else {
		// The reports of one build are generated within hours of each other, so two days around the
		// reported run bound the scan for its build id, which is not part of the sorting key.
		fmt.Fprintf(&sb, " and project in (select distinct project from %s.%s where tc_build_id = %d "+
			"and generated_time >= subtractDays(toDateTime(?), 2) and generated_time <= addDays(toDateTime(?), 2))",
			table.Database, table.Table, current.BuildID)
		args = append(args, current.Time, current.Time)
	}
	args = window.appendSQL(&sb, args)
	args = filter.appendSQL(&sb, args)
	sb.WriteString(") as m group by project_name, build_id) as b group by project_name) as d order by project_name limit 2000")

	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []siblingRow
	for rows.Next() {
		var r siblingRow
		var before, after []float64
		var valueCurrent, valuePrevious float64
		var inCurrent, inPrevious uint8
		if err := rows.Scan(&r.Project, &before, &after, &inCurrent, &valueCurrent, &inPrevious, &valuePrevious); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		c := compareSides(before, after)
		r.BuildsBefore, r.BuildsAfter = c.before.n, c.after.n
		r.MedianBefore, r.MedianAfter = roundStat(c.before.median), roundStat(c.after.median)
		r.Moved = movedBy(c)
		if c.before.n > 0 && c.after.n > 0 {
			r.PairsHigher = roundTo(100*c.sep, 0)
			// A before median of 0 (a count that was 0, say) has no percentages; the ranks judge
			// the sibling all the same, and a move from 0 is the most telling one.
			if c.before.median != 0 {
				r.ShiftPct = roundTo(c.shiftPct(), 1)
				r.NoisePct = roundTo(100*c.before.sigma()/math.Abs(c.before.median), 1)
			}
		}
		if inCurrent != 0 {
			r.ValueCurrent = &valueCurrent
		}
		if inPrevious != 0 && prevID > 0 {
			r.ValuePrev = &valuePrevious
			if inCurrent != 0 && valuePrevious != 0 {
				delta := roundTo(100*(valueCurrent-valuePrevious)/math.Abs(valuePrevious), 1)
				r.PairDeltaPct = &delta
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// siblingsAnswer counts how the siblings moved and says what that leaves as the cause.
func siblingsAnswer(out compareSiblingsOutput) string {
	counts := map[string]int{}
	for _, r := range out.Siblings {
		counts[r.Moved]++
	}
	var sb strings.Builder
	reported := "the reported project could not be measured in this window"
	direction, weak := "", false
	if r := out.Reported; r != nil {
		reported = fmt.Sprintf("the reported project: %s, median %s → %s (shift %+.1f%%, noise %.1f%%) over %d builds before and %d after",
			r.Moved, num(r.MedianBefore), num(r.MedianAfter), r.ShiftPct, r.NoisePct, r.BuildsBefore, r.BuildsAfter)
		direction, weak = strings.CutPrefix(r.Moved, "possibly_")
	}
	possibly := counts[movedPossiblyUp] + counts[movedPossiblyDown]
	judged := counts[movedUp] + counts[movedDown] + possibly + counts[movedFlat]
	fmt.Fprintf(&sb, "On %s / %s, %s. Of %d sibling(s): %d moved up, %d moved down, %d possibly moved, %d flat, %d with too few builds.",
		cmp.Or(out.MachineGroup, "unknown machine"), out.Mode, reported, out.Count, counts[movedUp], counts[movedDown], possibly, counts[movedFlat], counts[movedTooFew])
	together, maybe := counts[direction], counts["possibly_"+direction]
	switch {
	case judged == 0:
		sb.WriteString(" No sibling has enough builds to act as a control.")
	case direction != movedUp && direction != movedDown:
		sb.WriteString(" The reported project itself shows no shift in this window, so the siblings have nothing to confirm; trust check_step for its own history.")
	case 2*together > judged:
		fmt.Fprintf(&sb, " Most siblings (%d of %d) moved %s with it: the cause is shared by these tests — a common code path, the test harness, "+
			"or the image/machines of the pool — and is not specific to the reported test. Siblings alone cannot tell code from environment.", together, judged, direction)
	case together == 0 && maybe == 0:
		fmt.Fprintf(&sb, " No sibling moved %s with it, not even weakly: that speaks against a pool-wide, harness-wide or platform-wide cause and for one "+
			"specific to the reported test. It is as strong as the siblings are: check that they have enough builds and a noise_pct below the shift of the reported test.", direction)
	case together == 0:
		fmt.Fprintf(&sb, " No sibling moved %s clearly, but %d of %d show a possible shift that way: weak evidence of a shared cause, "+
			"and not enough to call the change specific to the reported test.", direction, maybe, judged)
	default:
		fmt.Fprintf(&sb, " %d of %d siblings moved %s with it (%d more possibly) and the rest did not: the cause is shared by a subset — look at what those tests have in common.",
			together, judged, direction, maybe)
	}
	if weak {
		sb.WriteString(" The shift of the reported project is itself only possible here, so read all of this as weak evidence.")
	}
	return sb.String()
}
