package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const searchMetricValuesDescription = "The history of one metric of one project, split into lanes: every group of the answer is one " +
	"machine group and test mode (machine_group, os, mode), because values of different machine groups or modes are not comparable and one " +
	"mixed series hides a step. For \"is this regression real\" call check_step first; use this tool for the series itself. " +
	"aggregate=\"daily\" gives one row per day and lane (builds, median, min, max) over the whole window: prefer it for trends and baselines. " +
	"Without aggregate you get per-build rows (value, machine, build type), newest first, cut by limit. " +
	"The window is the last `days` days, or absolute `from`/`to` dates, or the days around a build (around_tc_build_id) — use the last two " +
	"for anything that is not recent, since `days` counts back from today. " +
	"Filter with machine_group (copy it from a result), mode and build_type; machine takes a LIKE pattern such as " +
	"'intellij-linux-performance-aws%'. Never filter by the exact machine of a build: most agents are single-use cloud instances, so that " +
	"returns one row. Read `covered` and `notes`: they say when limit cut the answer, when a filter matched too few builds to judge anything, " +
	"and what to ask instead. database/table are optional — when omitted every table is scanned."

type searchMetricValuesInput struct {
	Project       string `json:"project"                      jsonschema:"Project name (exact match) to query values for"`
	MetricName    string `json:"metric_name"                  jsonschema:"Metric name (exact match in measures.name) to retrieve values for"`
	Branch        string `json:"branch,omitempty"             jsonschema:"Branch filter (default: master; with around_tc_build_id the branch of that build)"`
	Machine       string `json:"machine,omitempty"            jsonschema:"Optional machine filter: a LIKE pattern for a pool (e.g. 'intellij-linux-performance-aws%'), or a machine group name. An exact agent name works but usually matches one build, since agents are single-use; prefer machine_group."`
	MachineGroup  string `json:"machine_group,omitempty"      jsonschema:"Optional machine group filter: the machine_group value of a result (check_step, get_build, list_builds or this tool). Selects every agent of that hardware class."`
	Mode          string `json:"mode,omitempty"               jsonschema:"Optional test mode filter (exact match in the mode column), e.g. \"types2\"; \"default\" selects the runs without a mode. Omitted: runs of every mode, each mode as its own group. Tables without a mode column are skipped when it is set."`
	BuildType     string `json:"build_type,omitempty"         jsonschema:"Optional TeamCity build configuration filter (the build_type value of a result; LIKE pattern allowed)"`
	Database      string `json:"database,omitempty"           jsonschema:"Optional database to restrict the scan to"`
	Table         string `json:"table,omitempty"              jsonschema:"Optional table to restrict the scan to"`
	Days          int    `json:"days,omitempty"               jsonschema:"Lookback window in days, counted back from today (default 30, max 365). With around_tc_build_id: days before and after that build (default 15). With to and no from: days before to. Reached in full only when limit does not cut the answer short — the covered field says what came back."`
	From          string `json:"from,omitempty"               jsonschema:"Start of an absolute window, inclusive: a date (2026-09-01) or date and time (2026-09-01 12:00:00). Replaces days."`
	To            string `json:"to,omitempty"                 jsonschema:"End of an absolute window, inclusive: a date (the whole day counts) or date and time. Omitted with from: until now."`
	AroundBuildID int64  `json:"around_tc_build_id,omitempty" jsonschema:"Centre the window on this build of the project: it then reaches the given number of days before and after the build. Per-build rows are then the ones nearest to it."`
	Limit         int    `json:"limit,omitempty"              jsonschema:"Max rows returned (default 200, max 5000). Per-build rows are newest-first (nearest-first with around_tc_build_id), so a limit smaller than the window keeps the most recent days rather than sampling across it. The answer is also cut at about 20 KB."`
	Aggregate     string `json:"aggregate,omitempty"          jsonschema:"Set to \"daily\" for one row per calendar day and lane (build count, median, min, max) instead of raw per-build rows. Prefer it for any trend or baseline question: a daily series spans the whole window instead of collapsing to the most recent days, and median together with min is what separates a real level shift from noise."`
	GroupBy       string `json:"group_by,omitempty"           jsonschema:"With aggregate=daily: what a group is. \"machine_group,mode\" (default): one series per lane. \"machine_group\" or \"mode\": one series per value of that dimension only. \"none\": one pooled series per table, which mixes machines and modes — only for a metric known not to depend on them."`
}

type metricValueRow struct {
	GeneratedTime    string  `json:"generated_time"`
	BuildID          uint32  `json:"tc_build_id"`
	Value            float64 `json:"value"`
	Machine          string  `json:"machine,omitempty"               jsonschema:"Agent that ran the build. Its hardware class is the machine_group of the group."`
	BuildType        string  `json:"build_type,omitempty"            jsonschema:"TeamCity build configuration; given per row only when the group holds more than one, otherwise on the group"`
	BuildNumber      string  `json:"build_number,omitempty"          jsonschema:"Marketing build number, e.g. 261.27258.48 — FUS product_build without the product prefix. Absent for Dev Server runs."`
	InstallerBuildID uint32  `json:"tc_installer_build_id,omitempty" jsonschema:"TeamCity build id of the installer tested; tc_build_id identifies the perf-test run itself."`
}

// dailyBucket is one calendar day of a metric, aggregated over distinct builds. Median and min
// are the pair that answers "did the level shift": a real regression moves the median (and often
// the floor) and keeps it moved, while a noisy metric only throws occasional high outliers that
// leave both alone.
type dailyBucket struct {
	Date   string  `json:"date"   jsonschema:"Calendar day, YYYY-MM-DD"`
	Builds int     `json:"builds" jsonschema:"Distinct builds measured that day — the sample size behind median/min/max"`
	Median float64 `json:"median" jsonschema:"Median across that day's builds; the level to compare across days"`
	Min    float64 `json:"min"    jsonschema:"Fastest run that day (the floor)"`
	Max    float64 `json:"max"    jsonschema:"Slowest run that day; single-run outliers land here and say little on their own"`
}

type metricValueGroup struct {
	Database     string           `json:"database"`
	Table        string           `json:"table"`
	MachineGroup string           `json:"machine_group,omitempty" jsonschema:"Hardware class of the agents of this group (the grouping the dashboards use). Pass it back as machine_group to get this lane alone. Absent when the series is not split by machine."`
	OS           string           `json:"os,omitempty"`
	Mode         string           `json:"mode,omitempty"          jsonschema:"Test mode of this group; \"default\" for runs without a mode. Absent when the series is not split by mode."`
	BuildType    string           `json:"build_type,omitempty"    jsonschema:"TeamCity build configuration of every row of the group, when they share one"`
	Machines     int              `json:"machines,omitempty"      jsonschema:"Distinct agents among the rows. Equal to the number of rows for single-use instances; a small number means a few fixed agents take turns."`
	Rows         []metricValueRow `json:"rows,omitempty"          jsonschema:"Per-build measurements of this group ordered by generated_time desc. Absent when aggregate=daily."`
	Daily        []dailyBucket    `json:"daily,omitempty"         jsonschema:"Per-day aggregates of this group ordered by date desc. Present only when aggregate=daily."`
}

type searchMetricValuesOutput struct {
	Project    string             `json:"project"`
	MetricName string             `json:"metric_name"`
	Branch     string             `json:"branch"`
	Groups     []metricValueGroup `json:"groups"            jsonschema:"One group per source table, machine group and mode — a lane. Compare values within a group, never across groups. Empty if no data found."`
	Count      int                `json:"count"             jsonschema:"Rows returned across all groups — per-build measurements, or day buckets when aggregate=daily"`
	Covered    string             `json:"covered,omitempty" jsonschema:"The time span actually returned, and how much of the requested window it spans. When it is narrower than the window, limit cut the answer and data exists that you have not seen — never read it as the full history."`
	Notes      []string           `json:"notes,omitempty"   jsonschema:"Read these before drawing conclusions: they say why the result is empty, partial or too thin to judge, and what to ask instead. Missing when the answer is complete."`
}

const (
	aggregateDaily = "daily"

	groupByLane    = "machine_group,mode"
	groupByMachine = "machine_group"
	groupByMode    = "mode"
	groupByNone    = "none"

	// rowsByteBudget keeps a per-build answer well under the output limit of a tool call (about 25 KB).
	rowsByteBudget = 18000
)

// modeValue maps the "default" mode of the dashboards to the empty mode column of its runs.
func modeValue(mode string) string {
	if mode == defaultMode {
		return ""
	}
	return mode
}

func parseGroupBy(value string) (string, error) {
	switch normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(value)), " ", ""); normalized {
	case "", groupByLane, "mode,machine_group", "lane":
		return groupByLane, nil
	case groupByMachine, groupByMode, groupByNone:
		return normalized, nil
	default:
		return "", fmt.Errorf("group_by must be %q, %q, %q or %q, got %q", groupByLane, groupByMachine, groupByMode, groupByNone, value)
	}
}

func (s *service) searchMetricValues(ctx context.Context, _ *sdk.CallToolRequest, in searchMetricValuesInput) (*sdk.CallToolResult, searchMetricValuesOutput, error) {
	fail := failWith[searchMetricValuesOutput]
	if in.Project == "" {
		return fail(errors.New("project is required"))
	}
	if in.MetricName == "" {
		return fail(errors.New("metric_name is required"))
	}
	if in.Aggregate != "" && in.Aggregate != aggregateDaily {
		return fail(fmt.Errorf("aggregate must be %q or omitted, got %q", aggregateDaily, in.Aggregate))
	}
	groupBy, err := parseGroupBy(in.GroupBy)
	if err != nil {
		return fail(err)
	}
	filter := laneFilter{Machine: in.Machine, MachineGroup: in.MachineGroup, Mode: in.Mode, BuildType: in.BuildType}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return fail(err)
	}
	if tables, err = filter.tables(tables); err != nil {
		return fail(err)
	}
	limit := min(max(cmp.Or(in.Limit, 200), 1), 5000)
	daily := in.Aggregate == aggregateDaily

	out := searchMetricValuesOutput{Project: in.Project, MetricName: in.MetricName, Branch: cmp.Or(in.Branch, defaultBranch), Groups: []metricValueGroup{}}
	window, err := s.valuesWindow(ctx, tables, in, &out)
	if err != nil {
		return fail(err)
	}
	query := seriesQuery{project: in.Project, metric: in.MetricName, branch: out.Branch, filter: filter, window: window}

	sql, args := valuesSQL(tables, query, daily, groupBy)
	rows, err := s.db.Query(ctx, sql, append(args, limit)...)
	if err != nil {
		return fail(fmt.Errorf("search_metric_values: %w", err))
	}
	defer rows.Close()
	read, err := readValues(rows, &out, daily, groupBy)
	if err != nil {
		return fail(err)
	}
	finishGroups(out.Groups)

	out.Covered = coveredSpan(read.oldest, read.newest, window.requestedDays())
	if out.Count == 0 {
		filters := append([]string{
			fmt.Sprintf("project=%q", in.Project),
			fmt.Sprintf("metric_name=%q", in.MetricName),
			fmt.Sprintf("branch=%q", out.Branch),
			window.describe(),
		}, filter.describe()...)
		out.Notes = append(out.Notes, noRowsNote("measurement", filters, tables),
			"metric_name and project must match exactly — list the real ones with search_metric_names / list_projects before concluding the metric has no data")
		out.Notes = append(out.Notes, s.missingSeriesHints(ctx, tables, query)...)
	}
	if note := s.thinResultNote(ctx, tables, in.Project, in.MetricName, out.Branch, window, filter, read.builds); note != "" {
		out.Notes = append(out.Notes, note)
	}
	if note := narrowedWindowNote(out.Count, read.total, limit, read.sizeCut, window, out.Covered, daily); note != "" {
		out.Notes = append(out.Notes, note)
	}
	if in.AroundBuildID > 0 && !daily && out.Count > 0 && !slices.ContainsFunc(out.Groups, func(g metricValueGroup) bool {
		return slices.ContainsFunc(g.Rows, func(r metricValueRow) bool { return int64(r.BuildID) == in.AroundBuildID })
	}) {
		out.Notes = append(out.Notes, fmt.Sprintf("build %d itself is not among the rows: it recorded no %q value matching the filters", in.AroundBuildID, in.MetricName))
	}
	if !daily && len(out.Groups) > 1 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d lanes (machine group + mode) share this answer; their levels are not comparable. "+
			"Pass machine_group and mode to get one lane with more history.", len(out.Groups)))
	}
	return nil, out, nil
}

// valuesSQL renders the query of search_metric_values without its trailing limit argument: per-build
// rows, or one row per day and group.
func valuesSQL(tables []tableRef, query seriesQuery, daily bool, groupBy string) (string, []any) {
	innerSQL, args := buildUnion(tables, query.perTable)
	if daily {
		groupExpr, modeExpr := "''", "''"
		if groupBy == groupByLane || groupBy == groupByMachine {
			groupExpr = machineGroupSQL("machine_name")
		}
		if groupBy == groupByLane || groupBy == groupByMode {
			modeExpr = "mode_name"
		}
		// `distinct` first: a build can appear more than once per (day, table), and duplicates would
		// double-weight it in the median.
		return "select db_name, table_name, " + groupExpr + " as machine_group, " + modeExpr + " as mode_group, " +
			"toString(toDate(gen_time)) as day, " +
			"toUInt32(count()) as builds, quantileExact(0.5)(value) as med, " +
			"min(value) as lo, max(value) as hi, toUInt64(count() over ()) as total from (" +
			"select distinct db_name, table_name, gen_time, build_id, value, machine_name, mode_name from (" + innerSQL + ") as d" +
			") as u group by db_name, table_name, machine_group, mode_group, day order by day desc limit ?", args
	}
	order := "gen_time desc"
	if query.window.center != "" {
		order = "abs(toInt64(toUnixTimestamp(gen_time)) - toInt64(toUnixTimestamp(toDateTime(?))))"
		args = append(args, query.window.center)
	}
	return "select db_name, table_name, toString(gen_time) as stamp, build_id, value, " +
		"bc1, bc2, bc3, inst_id, machine_name, mode_name, build_type, toUInt64(count() over ()) as total from (" +
		innerSQL + ") as u order by " + order + " limit ?", args
}

// valuesRead is what reading the rows of search_metric_values tells besides the rows themselves.
type valuesRead struct {
	newest, oldest string // stamps (or days) of the newest and the oldest row
	total          int    // rows the query matched before limit
	builds         int    // builds behind the rows returned
	sizeCut        bool   // the size budget, not limit, ended the answer
}

// readValues puts the rows of the query into the groups of the answer, one group per lane.
func readValues(rows chRows, out *searchMetricValuesOutput, daily bool, groupBy string) (valuesRead, error) {
	var read valuesRead
	groupIndex := make(map[laneKey]int)
	group := func(key laneKey) *metricValueGroup {
		idx, ok := groupIndex[key]
		if !ok {
			idx = len(out.Groups)
			groupIndex[key] = idx
			out.Groups = append(out.Groups, metricValueGroup{
				Database: key.Database, Table: key.Table, MachineGroup: key.Group, Mode: key.Mode, OS: machineOS("", key.Group),
			})
		}
		return &out.Groups[idx]
	}
	span := func(stamp string) {
		if read.newest == "" || stamp > read.newest {
			read.newest = stamp
		}
		if read.oldest == "" || stamp < read.oldest {
			read.oldest = stamp
		}
	}
	var total uint64
	// The size of the per-build rows as the answer will hold them. The build type of a row counts
	// only once its lane holds two: finishGroups moves a shared one to the group.
	type typeSize struct {
		first string
		bytes int
		mixed bool
	}
	bytes, types := 0, make(map[laneKey]*typeSize)
	for rows.Next() {
		var key laneKey
		if daily {
			var b dailyBucket
			var count uint32
			if err := rows.Scan(&key.Database, &key.Table, &key.Group, &key.Mode, &b.Date, &count, &b.Median, &b.Min, &b.Max, &total); err != nil {
				return read, fmt.Errorf("scan: %w", err)
			}
			if groupBy == groupByLane || groupBy == groupByMode {
				key.Mode = modeLabel(key.Mode)
			}
			b.Builds = int(count)
			read.builds += b.Builds
			span(b.Date)
			g := group(key)
			g.Daily = append(g.Daily, b)
		} else {
			var r metricValueRow
			var bc1, bc2, bc3 uint16
			var mode string
			if err := rows.Scan(&key.Database, &key.Table, &r.GeneratedTime, &r.BuildID, &r.Value,
				&bc1, &bc2, &bc3, &r.InstallerBuildID, &r.Machine, &mode, &r.BuildType, &total); err != nil {
				return read, fmt.Errorf("scan: %w", err)
			}
			r.BuildNumber = formatBuildNumber(bc1, bc2, bc3)
			key.Group, key.Mode = machineGroupOf(r.Machine), modeLabel(mode)
			bare := r
			bare.BuildType = ""
			size := jsonRowSize(bare)
			typeBytes := jsonRowSize(r) - size
			switch t, known := types[key]; {
			case !known:
				types[key] = &typeSize{first: r.BuildType, bytes: typeBytes}
			case t.mixed:
				size += typeBytes
			case r.BuildType != t.first:
				t.mixed = true
				size += t.bytes + typeBytes
			default:
				t.bytes += typeBytes
			}
			if bytes += size; bytes > rowsByteBudget {
				read.sizeCut = true
				break
			}
			read.builds++
			span(r.GeneratedTime)
			g := group(key)
			g.Rows = append(g.Rows, r)
		}
		out.Count++
	}
	read.total = int(total)
	if err := rows.Err(); err != nil {
		return read, fmt.Errorf("rows: %w", err)
	}
	return read, nil
}

// valuesWindow resolves the window parameters, in order of precedence: around a build, absolute
// from/to, the last `days` days.
func (s *service) valuesWindow(ctx context.Context, tables []tableRef, in searchMetricValuesInput, out *searchMetricValuesOutput) (timeWindow, error) {
	absolute, isAbsolute, err := absoluteWindow(in.From, in.To)
	if err != nil {
		return timeWindow{}, err
	}
	switch {
	case in.AroundBuildID != 0 && isAbsolute:
		return timeWindow{}, errors.New("pass either around_tc_build_id or from/to, not both")
	case in.AroundBuildID != 0:
		located, err := s.locateBuild(ctx, tables, in.Project, in.AroundBuildID)
		if err != nil {
			return timeWindow{}, err
		}
		out.Branch = cmp.Or(in.Branch, located.Branch)
		days := min(max(cmp.Or(in.Days, 15), 1), 365)
		return timeWindow{center: located.Time, daysBefore: days, daysAfter: days}, nil
	case isAbsolute:
		if absolute.from == "" {
			// `to` alone: the `days` before it.
			to, err := time.Parse(stampLayout, absolute.to)
			if err != nil {
				return timeWindow{}, err
			}
			absolute.from = to.AddDate(0, 0, -min(max(cmp.Or(in.Days, 30), 1), 365)).Format(stampLayout)
		}
		return absolute, nil
	default:
		return timeWindow{days: min(max(cmp.Or(in.Days, 30), 1), 365)}, nil
	}
}

// finishGroups puts the largest lane first and moves a build type shared by all rows of a group
// from the rows to the group.
func finishGroups(groups []metricValueGroup) {
	for i := range groups {
		g := &groups[i]
		if len(g.Rows) == 0 {
			continue
		}
		machines := make(map[string]struct{}, len(g.Rows))
		shared := true
		for _, r := range g.Rows {
			machines[r.Machine] = struct{}{}
			shared = shared && r.BuildType == g.Rows[0].BuildType
		}
		g.Machines = len(machines)
		g.OS = machineOS(g.Rows[0].Machine, g.MachineGroup)
		// Rows arrive nearest-first when the window is centred on a build.
		slices.SortStableFunc(g.Rows, func(a, b metricValueRow) int {
			return cmp.Or(strings.Compare(b.GeneratedTime, a.GeneratedTime), cmp.Compare(b.BuildID, a.BuildID))
		})
		if shared {
			g.BuildType = g.Rows[0].BuildType
			for j := range g.Rows {
				g.Rows[j].BuildType = ""
			}
		}
	}
	size := func(g metricValueGroup) int {
		builds := len(g.Rows)
		for _, d := range g.Daily {
			builds += d.Builds
		}
		return builds
	}
	slices.SortStableFunc(groups, func(a, b metricValueGroup) int { return cmp.Compare(size(b), size(a)) })
}

// missingSeriesHints says why a project and metric returned nothing: the metric exists under another
// name, the project does, or the names are right and the branch or the window is not.
func (s *service) missingSeriesHints(ctx context.Context, tables []tableRef, q seriesQuery) []string {
	if similar := s.similarMetrics(ctx, tables, q.project, q.metric, q.window); len(similar) > 0 {
		if slices.Contains(similar, q.metric) {
			return []string{fmt.Sprintf("project %q does record %q in this window, so branch=%q or the filters exclude every build of it", q.project, q.metric, q.branch)}
		}
		return []string{fmt.Sprintf("project %q records no metric %q in this window; its metrics with a similar name: %s", q.project, q.metric, quoteJoin(similar))}
	}
	if similar := s.similarProjects(ctx, tables, q.project, q.window); len(similar) > 0 {
		if slices.Contains(similar, q.project) {
			return []string{fmt.Sprintf("project %q exists but records no metric resembling %q in this window; list its metrics with search_metric_names(project, name_contains=...)", q.project, q.metric)}
		}
		return []string{fmt.Sprintf("no project %q has data in this window; projects with a similar name: %s", q.project, quoteJoin(similar))}
	}
	return nil
}

// coveredSpan renders the span the answer actually covers, e.g.
// "2026-09-03..2026-09-09 (7 of 90 requested days)" when `limit` cut it short, or
// "2026-07-11..2026-09-09 (full 60-day window)" when it did not. The row list alone cannot show
// this: an answer cut short by `limit` looks complete, just shorter.
//
// The window filter is `generated_time > now() - days`, which straddles a partial day at each end,
// so an untruncated answer can span days+1 calendar dates. Reporting that as "61 of 60 requested
// days" reads as a bug and costs the field the trust it exists to earn, so a span that reaches the
// requested window is named as full rather than counted. days is 0 for a window without a fixed
// length (from without to); the span is then given alone.
func coveredSpan(oldest, newest string, days int) string {
	if oldest == "" || newest == "" {
		return ""
	}
	from, to := dayOf(oldest), dayOf(newest)
	span := from + ".." + to
	o, errO := time.Parse(time.DateOnly, from)
	n, errN := time.Parse(time.DateOnly, to)
	if errO != nil || errN != nil || days <= 0 {
		return span
	}
	if covered := int(n.Sub(o).Hours()/24) + 1; covered < days {
		return fmt.Sprintf("%s (%d of %d requested days)", span, covered, days)
	}
	return fmt.Sprintf("%s (full %d-day window)", span, days)
}

func dayOf(stamp string) string {
	if len(stamp) < len(time.DateOnly) {
		return stamp
	}
	return stamp[:len(time.DateOnly)]
}

// narrowedWindowNote fires when the answer was cut, by `limit` or by the size budget. Because rows
// come back newest-first, truncation does not thin the window evenly — it discards the OLD end.
// Asking for 90 days of a project that runs ~36 builds/day and taking 200 rows returns about six
// days, all of them recent, while looking like a full history. A caller that misses this computes
// its "long-run baseline" from a window that may lie entirely after the change it was asked to
// explain, and then reports the change as noise. Say so loudly, and name the way out.
func narrowedWindowNote(returned, total, limit int, sizeCut bool, window timeWindow, covered string, daily bool) string {
	if !sizeCut && total <= returned {
		return ""
	}
	unit, escape := "row", `Re-ask with aggregate="daily" to get the whole window as one row per day and lane, narrow it to one lane with machine_group and mode, or raise limit`
	if daily {
		unit, escape = "day row", "Raise limit to cover the whole window, or narrow it to one lane with machine_group and mode"
	}
	cut := fmt.Sprintf("limit=%d %ss", limit, unit)
	if sizeCut {
		cut = fmt.Sprintf("%d rows, the size budget of one answer (limit=%d allowed more)", returned, limit)
		escape = `Re-ask with aggregate="daily", narrow the window with from/to or around_tc_build_id, or filter to one lane with machine_group and mode`
	}
	order, missing := "newest-first", "older data exists and is NOT included"
	if window.center != "" && !daily {
		order, missing = "nearest to the build first", "builds further from it exist and are NOT included"
	}
	return fmt.Sprintf("TRUNCATED at %s, %s: %d of %d matching %ss returned; this answer covers only %s — %s. "+
		"Do not read it as the full history, and do not compute a baseline or call a change noise from it: the window may lie entirely on one side of the change you are investigating. %s.",
		cut, order, returned, max(total, returned), unit, cmp.Or(covered, "an unknown part of "+window.describe()), missing, escape)
}
