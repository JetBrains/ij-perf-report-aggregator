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
	"before and after the reported build and whether it moved. Use it after check_step to tell what the change is specific to: " +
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
	Moved        string   `json:"moved"                      jsonschema:"up, down, flat, or too_few_builds"`
	BuildsBefore int      `json:"builds_before"`
	MedianBefore float64  `json:"median_before"`
	BuildsAfter  int      `json:"builds_after"`
	MedianAfter  float64  `json:"median_after"`
	ShiftPct     float64  `json:"shift_pct"                  jsonschema:"After median minus before median, in percent of the before median"`
	NoisePct     float64  `json:"noise_pct"                  jsonschema:"Interquartile range of the before builds in percent of their median: the shift a sibling shows without any change"`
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
	"before/after: the builds of that project on the same machine group and mode with a build id below / from tc_build_id on, within `days` days.",
	"moved: up or down when the median moved by more than the interquartile range of the before builds and by more than 2%; flat otherwise; " +
		"too_few_builds with fewer than 5 builds before or 3 after. With a before median of 0, shift_pct and noise_pct are 0 and only the first rule applies.",
	"Siblings that move together share the cause, whatever it is: a common code path, the harness, the image or the machines of the pool. " +
		"Flat siblings rule out every pool-wide and platform-wide cause alike and leave something specific to the reported test.",
}

const (
	movedUp     = "up"
	movedDown   = "down"
	movedFlat   = "flat"
	movedTooFew = "too_few_builds"
)

func (s *service) compareSiblings(ctx context.Context, _ *sdk.CallToolRequest, in compareSiblingsInput) (*sdk.CallToolResult, compareSiblingsOutput, error) {
	fail := func(err error) (*sdk.CallToolResult, compareSiblingsOutput, error) {
		return nil, compareSiblingsOutput{}, err
	}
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
	case movedFlat:
		return 1
	default:
		return 2
	}
}

// likeEscape makes a literal usable inside a LIKE pattern.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// querySiblings aggregates, per project of the family, the metric before and after the reported build
// on its machine group and mode. An empty pattern takes the projects that ran in the reported build.
func (s *service) querySiblings(ctx context.Context, table tableRef, metric string, current locatedBuild, prevID int64, pattern string, days int) ([]siblingRow, error) {
	window := timeWindow{center: current.Time, daysBefore: days, daysAfter: days}
	filter := laneFilter{MachineGroup: current.Group}
	if table.HasMode {
		filter.Mode = current.Mode
	}
	var sb strings.Builder
	// Build ids are numbers from validated input, so they are written into the query; everything else is bound.
	fmt.Fprintf(&sb, "select project_name, "+
		"toUInt32(uniqExactIf(build_id, build_id < %[1]d)) as builds_before, "+
		"quantileExactIf(0.5)(value, build_id < %[1]d) as median_before, "+
		"quantileExactIf(0.25)(value, build_id < %[1]d) as q1_before, "+
		"quantileExactIf(0.75)(value, build_id < %[1]d) as q3_before, "+
		"toUInt32(uniqExactIf(build_id, build_id >= %[1]d)) as builds_after, "+
		"quantileExactIf(0.5)(value, build_id >= %[1]d) as median_after, "+
		"toUInt8(countIf(build_id = %[1]d) > 0) as in_current, maxIf(value, build_id = %[1]d) as value_current, "+
		"toUInt8(countIf(build_id = %[2]d) > 0) as in_previous, maxIf(value, build_id = %[2]d) as value_previous "+
		"from (select distinct toString(project) as project_name, generated_time as gen_time, tc_build_id as build_id, toFloat64(m_value) as value "+
		"from %[3]s.%[4]s array join `measures.name` as m_name, `measures.value` as m_value where m_name = ? and branch = ?",
		current.BuildID, prevID, table.Database, table.Table)
	args := []any{metric, current.Branch}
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
	sb.WriteString(") as d group by project_name order by project_name limit 2000")

	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []siblingRow
	for rows.Next() {
		var r siblingRow
		var before, after uint32
		var q1, q3, valueCurrent, valuePrevious float64
		var inCurrent, inPrevious uint8
		if err := rows.Scan(&r.Project, &before, &r.MedianBefore, &q1, &q3, &after, &r.MedianAfter,
			&inCurrent, &valueCurrent, &inPrevious, &valuePrevious); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		r.BuildsBefore, r.BuildsAfter = int(before), int(after)
		// A median over no builds is NaN in ClickHouse; it must not reach the JSON.
		if before == 0 {
			r.MedianBefore, q1, q3 = 0, 0, 0
		}
		if after == 0 {
			r.MedianAfter = 0
		}
		r.Moved = movedTooFew
		if before > 0 && after > 0 {
			shift, spread := r.MedianAfter-r.MedianBefore, q3-q1
			// A before median of 0 (a count that was 0, say) leaves the percentages at 0; the
			// sibling is still judged by the shift against the spread, as a move from 0 is the most
			// telling one.
			if r.MedianBefore != 0 {
				r.ShiftPct = roundTo(100*shift/math.Abs(r.MedianBefore), 1)
				r.NoisePct = roundTo(100*spread/math.Abs(r.MedianBefore), 1)
			}
			switch {
			case before < minBeforeBuilds || after < minAfterBuilds:
			case math.Abs(shift) <= spread, r.MedianBefore != 0 && math.Abs(r.ShiftPct) <= 2:
				r.Moved = movedFlat
			case shift > 0:
				r.Moved = movedUp
			default:
				r.Moved = movedDown
			}
		}
		r.MedianBefore, r.MedianAfter = roundStat(r.MedianBefore), roundStat(r.MedianAfter)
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
	direction := ""
	if r := out.Reported; r != nil {
		reported = fmt.Sprintf("the reported project: %s, median %s → %s (%+.1f%%, noise %.1f%%) over %d builds before and %d after",
			r.Moved, num(r.MedianBefore), num(r.MedianAfter), r.ShiftPct, r.NoisePct, r.BuildsBefore, r.BuildsAfter)
		direction = r.Moved
	}
	judged := counts[movedUp] + counts[movedDown] + counts[movedFlat]
	fmt.Fprintf(&sb, "On %s / %s, %s. Of %d sibling(s): %d moved up, %d moved down, %d flat, %d with too few builds.",
		cmp.Or(out.MachineGroup, "unknown machine"), out.Mode, reported, out.Count, counts[movedUp], counts[movedDown], counts[movedFlat], counts[movedTooFew])
	together := counts[direction]
	switch {
	case judged == 0:
		sb.WriteString(" No sibling has enough builds to act as a control.")
	case direction != movedUp && direction != movedDown:
		sb.WriteString(" The reported project itself shows no shift in this window, so the siblings have nothing to confirm; trust check_step for its own history.")
	case 2*together > judged:
		fmt.Fprintf(&sb, " Most siblings (%d of %d) moved %s with it: the cause is shared by these tests — a common code path, the test harness, "+
			"or the image/machines of the pool — and is not specific to the reported test. Siblings alone cannot tell code from environment.", together, judged, direction)
	case together == 0:
		fmt.Fprintf(&sb, " No sibling moved %s with it: pool-wide, harness-wide and platform-wide causes are ruled out; the change is specific to the reported test.", direction)
	default:
		fmt.Fprintf(&sb, " %d of %d siblings moved %s with it and the rest did not: the cause is shared by a subset — look at what those tests have in common.", together, judged, direction)
	}
	return sb.String()
}
