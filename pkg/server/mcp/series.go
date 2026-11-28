package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/installer"
	sql_util "github.com/JetBrains/ij-perf-report-aggregator/pkg/sql-util"
)

// stampLayout is how ClickHouse prints a DateTime and how the tools pass one back. Stamps stay text
// in the server's time zone end to end, so no tool has to know that zone.
const stampLayout = "2006-01-02 15:04:05"

// timeWindow is the period a history query covers: the last `days` days, an absolute from/to range,
// or the days around a point in time (the generated_time of a build).
type timeWindow struct {
	days int

	from string // inclusive stamp
	to   string // exclusive stamp

	center                string // stamp
	daysBefore, daysAfter int
}

func (w timeWindow) appendSQL(sb *strings.Builder, args []any) []any {
	switch {
	case w.center != "":
		sb.WriteString(" and generated_time >= subtractDays(toDateTime(?), ?) and generated_time <= addDays(toDateTime(?), ?)")
		return append(args, w.center, w.daysBefore, w.center, w.daysAfter)
	case w.from != "" || w.to != "":
		if w.from != "" {
			sb.WriteString(" and generated_time >= toDateTime(?)")
			args = append(args, w.from)
		}
		if w.to != "" {
			sb.WriteString(" and generated_time < toDateTime(?)")
			args = append(args, w.to)
		}
		return args
	default:
		sb.WriteString(" and generated_time > subtractDays(now(), ?)")
		return append(args, w.days)
	}
}

// describe names the window in the words of the parameters that set it.
func (w timeWindow) describe() string {
	switch {
	case w.center != "":
		return fmt.Sprintf("%d days before to %d days after %s", w.daysBefore, w.daysAfter, w.center)
	case w.from != "" && w.to != "":
		return fmt.Sprintf("from %s to %s", w.from, w.to)
	case w.from != "":
		return "from " + w.from
	case w.to != "":
		return "up to " + w.to
	default:
		return fmt.Sprintf("last %dd", w.days)
	}
}

// requestedDays is the length of the window in days, 0 when it has no fixed length.
func (w timeWindow) requestedDays() int {
	switch {
	case w.center != "":
		return w.daysBefore + w.daysAfter
	case w.from != "" && w.to != "":
		from, errFrom := time.Parse(stampLayout, w.from)
		to, errTo := time.Parse(stampLayout, w.to)
		if errFrom != nil || errTo != nil {
			return 0
		}
		return max(int(to.Sub(from).Hours()+23)/24, 1)
	case w.from != "" || w.to != "":
		return 0
	default:
		return w.days
	}
}

// parseStamp reads a date or date-time parameter. endOfRange turns it into the exclusive upper bound
// of a range: the day after a date, the second after a time.
func parseStamp(field, value string, endOfRange bool) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if day, err := time.Parse(time.DateOnly, value); err == nil {
		if endOfRange {
			day = day.AddDate(0, 0, 1)
		}
		return day.Format(stampLayout), nil
	}
	for _, layout := range []string{stampLayout, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339} {
		if stamp, err := time.Parse(layout, value); err == nil {
			if endOfRange {
				stamp = stamp.Add(time.Second)
			}
			return stamp.Format(stampLayout), nil
		}
	}
	return "", fmt.Errorf("%s must be a date (2026-09-24) or a date and time (2026-09-24 03:59:38), got %q", field, value)
}

// absoluteWindow builds the window of the from/to parameters. The bool is false when neither is set.
func absoluteWindow(from, to string) (timeWindow, bool, error) {
	var w timeWindow
	var err error
	if w.from, err = parseStamp("from", from, false); err != nil {
		return timeWindow{}, false, err
	}
	if w.to, err = parseStamp("to", to, true); err != nil {
		return timeWindow{}, false, err
	}
	if w.from != "" && w.to != "" && w.from >= w.to {
		return timeWindow{}, false, fmt.Errorf("from (%s) must be before to (%s)", from, to)
	}
	return w, w.from != "" || w.to != "", nil
}

// buildPoint is one measurement of a metric: the value a build recorded, with everything that says
// which lane it belongs to.
type buildPoint struct {
	Database, Table string
	Time            string // generated_time stamp
	BuildID         uint32
	Value           float64
	Machine         string
	Group           string // machineGroupOf(Machine)
	Mode            string // modeLabel form
	BuildType       string
	InstallerID     uint32
	BuildNumber     string
}

func (p buildPoint) lane() laneKey {
	return laneKey{Database: p.Database, Table: p.Table, Group: p.Group, Mode: p.Mode}
}

// seriesQuery selects the measurements of one project and metric.
type seriesQuery struct {
	project, metric, branch string
	filter                  laneFilter
	window                  timeWindow
}

// seriesColumns is the column list of perTable, in order.
const seriesColumns = "db_name, table_name, gen_time, build_id, value, bc1, bc2, bc3, inst_id, machine_name, mode_name, build_type"

// perTable renders the query over one report table. Name and value are joined as parallel arrays:
// indexing back into them via arrayEnumerate (`measures.name`[idx]) copies the whole array into every
// joined row — quadratic in the measure count, and reports with thousands of measures blew past
// max_memory_usage on a single day's data.
func (q seriesQuery) perTable(r tableRef) (string, []any) {
	buildComponentsExpr := absentBuildComponentsSQL
	if r.HasBuildComponents {
		buildComponentsExpr = correctedBuildComponentsSQL
	}
	installerIDExpr := "toUInt32(0) as inst_id"
	if r.HasInstallerID {
		installerIDExpr = "toUInt32(tc_installer_build_id) as inst_id"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb,
		"select ? as db_name, ? as table_name, "+
			"generated_time as gen_time, tc_build_id as build_id, "+
			"toFloat64(m_value) as value, "+
			"%s, %s, "+
			"toString(machine) as machine_name, %s as mode_name, %s as build_type "+
			"from %s.%s array join `measures.name` as m_name, `measures.value` as m_value "+
			"where project = ? and m_name = ?",
		buildComponentsExpr, installerIDExpr, modeColumnSQL(r), buildTypeColumnSQL(r), r.Database, r.Table)
	args := []any{r.Database, r.Table, q.project, q.metric}
	args = q.window.appendSQL(&sb, args)
	if q.branch != "" {
		sb.WriteString(" and branch = ?")
		args = append(args, q.branch)
	}
	args = q.filter.appendSQL(&sb, args)
	return sb.String(), args
}

// maxSeriesRows bounds what one history query brings into the server. A project that runs a hundred
// builds a day stays under it for a window of half a year.
const maxSeriesRows = 20000

// fetchSeries returns the measurements matching the query, oldest first. The bool is true when
// maxSeriesRows cut the answer; the rows kept are then the ones nearest to the centre of the window,
// or the newest ones when the window has no centre.
func (s *service) fetchSeries(ctx context.Context, tables []tableRef, q seriesQuery) ([]buildPoint, bool, error) {
	innerSQL, args := buildUnion(tables, q.perTable)
	order := "gen_time desc"
	if q.window.center != "" {
		order = "abs(toInt64(toUnixTimestamp(gen_time)) - toInt64(toUnixTimestamp(toDateTime(?))))"
		args = append(args, q.window.center)
	}
	// `distinct`: a build can be stored twice, and a duplicate would count double in every statistic.
	sql := "select db_name, table_name, toString(gen_time) as stamp, build_id, value, bc1, bc2, bc3, inst_id, " +
		"machine_name, mode_name, build_type from (select distinct " + seriesColumns + " from (" + innerSQL + ") as u) as d " +
		"order by " + order + " limit ?"
	args = append(args, maxSeriesRows)

	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var points []buildPoint
	for rows.Next() {
		var p buildPoint
		var bc1, bc2, bc3 uint16
		if err := rows.Scan(&p.Database, &p.Table, &p.Time, &p.BuildID, &p.Value, &bc1, &bc2, &bc3, &p.InstallerID,
			&p.Machine, &p.Mode, &p.BuildType); err != nil {
			return nil, false, fmt.Errorf("scan: %w", err)
		}
		p.BuildNumber = formatBuildNumber(bc1, bc2, bc3)
		p.Group = machineGroupOf(p.Machine)
		p.Mode = modeLabel(p.Mode)
		points = append(points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("rows: %w", err)
	}
	slices.SortStableFunc(points, comparePoints)
	return points, len(points) >= maxSeriesRows, nil
}

// comparePoints orders measurements as the dashboards and the degradation detector do: by the time
// the report was generated, then by build id.
func comparePoints(a, b buildPoint) int {
	return cmp.Or(strings.Compare(a.Time, b.Time), cmp.Compare(a.BuildID, b.BuildID))
}

// lane is the series of one lane, oldest first, one point per build.
type lane struct {
	laneKey

	points []buildPoint
}

// indexOf returns the position of a build in the lane, -1 when it did not run there.
func (l *lane) indexOf(buildID uint32) int {
	return slices.IndexFunc(l.points, func(p buildPoint) bool { return p.BuildID == buildID })
}

// firstAtOrAfter returns the position of the first build generated at or after the stamp.
func (l *lane) firstAtOrAfter(stamp string) int {
	i := slices.IndexFunc(l.points, func(p buildPoint) bool { return p.Time >= stamp })
	if i < 0 {
		return len(l.points)
	}
	return i
}

// uniqueBuilds keeps the first measurement of every build in every lane, in the given order: a build
// that reported the metric more than once, or whose report was stored twice, weighs the same as any
// other build.
func uniqueBuilds(points []buildPoint) []buildPoint {
	type buildInLane struct {
		laneKey

		build uint32
	}
	seen := make(map[buildInLane]struct{}, len(points))
	out := make([]buildPoint, 0, len(points))
	for _, p := range points {
		key := buildInLane{p.lane(), p.BuildID}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

// groupLanes splits measurements (oldest first) into lanes, largest first, one point per build.
func groupLanes(points []buildPoint) []*lane {
	index := make(map[laneKey]*lane)
	var lanes []*lane
	for _, p := range uniqueBuilds(points) {
		key := p.lane()
		l, ok := index[key]
		if !ok {
			l = &lane{laneKey: key}
			index[key] = l
			lanes = append(lanes, l)
		}
		l.points = append(l.points, p)
	}
	slices.SortStableFunc(lanes, func(a, b *lane) int { return cmp.Compare(len(b.points), len(a.points)) })
	return lanes
}

// locatedBuild says where a build recorded a project: the lane dimensions of that run.
type locatedBuild struct {
	Database, Table string
	BuildID         uint32
	Branch          string
	Machine         string
	Group           string
	Mode            string
	BuildType       string
	Time            string
	InstallerID     uint32
}

func (b locatedBuild) lane() laneKey {
	return laneKey{Database: b.Database, Table: b.Table, Group: b.Group, Mode: b.Mode}
}

// locateBuilds finds the runs of a project in the given builds, oldest first. It reads no measures,
// and the project narrows the scan to its part of the sorting key, so it is the cheap way to learn
// when and where a build ran.
func (s *service) locateBuilds(ctx context.Context, tables []tableRef, project string, buildIDs []uint32) ([]locatedBuild, error) {
	perTable := func(r tableRef) (string, []any) {
		installerIDExpr := "toUInt32(0) as inst_id"
		if r.HasInstallerID {
			installerIDExpr = "toUInt32(tc_installer_build_id) as inst_id"
		}
		return fmt.Sprintf("select ? as db_name, ? as table_name, tc_build_id as build_id, toString(branch) as branch_name, "+
				"toString(machine) as machine_name, %s as mode_name, %s as build_type, generated_time as gen_time, %s "+
				"from %s.%s where project = ? and tc_build_id in ?",
				modeColumnSQL(r), buildTypeColumnSQL(r), installerIDExpr, r.Database, r.Table),
			[]any{r.Database, r.Table, project, buildIDs}
	}
	innerSQL, args := buildUnion(tables, perTable)
	rows, err := s.db.Query(ctx, "select distinct db_name, table_name, build_id, branch_name, machine_name, mode_name, build_type, "+
		"toString(gen_time) as stamp, inst_id from ("+innerSQL+") as u order by stamp, build_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []locatedBuild
	for rows.Next() {
		var b locatedBuild
		if err := rows.Scan(&b.Database, &b.Table, &b.BuildID, &b.Branch, &b.Machine, &b.Mode, &b.BuildType, &b.Time, &b.InstallerID); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		b.Group = machineGroupOf(b.Machine)
		b.Mode = modeLabel(b.Mode)
		out = append(out, b)
	}
	return out, rows.Err()
}

// locateBuild is locateBuilds for one build that must exist: the first run of the project in it.
func (s *service) locateBuild(ctx context.Context, tables []tableRef, project string, buildID int64) (locatedBuild, error) {
	if buildID <= 0 || buildID > int64(^uint32(0)) {
		return locatedBuild{}, errors.New("tc_build_id must be a positive TeamCity build id")
	}
	found, err := s.locateBuilds(ctx, tables, project, []uint32{uint32(buildID)})
	if err != nil {
		return locatedBuild{}, fmt.Errorf("locate build: %w", err)
	}
	if len(found) == 0 {
		return locatedBuild{}, s.buildNotFoundError(ctx, tables, project, buildID)
	}
	return found[0], nil
}

// buildNotFoundError says that a build holds no run of the project, and which projects have a similar
// name: a mistyped project is the usual reason.
func (s *service) buildNotFoundError(ctx context.Context, tables []tableRef, project string, buildID int64) error {
	msg := fmt.Sprintf("tc_build_id=%d has no run of project=%q in any of %d table(s): %s. "+
		"The project must match exactly", buildID, project, len(tables), scannedTables(tables))
	if similar := s.similarProjects(ctx, tables, project, timeWindow{days: 90}); len(similar) > 0 {
		msg += "; projects with a similar name: " + quoteJoin(similar)
	} else {
		msg += "; find it with list_projects(project_contains=...), or look the build up with get_build"
	}
	return errors.New(msg)
}

// tablesOf returns the tables of the given (database, table) pairs.
func tablesOf(tables []tableRef, database, table string) []tableRef {
	out := make([]tableRef, 0, 1)
	for _, r := range tables {
		if r.Database == database && r.Table == table {
			out = append(out, r)
		}
	}
	return out
}

// buildCommits is the change list TeamCity attributes to a build, as the installer table stores it:
// one newest-first list of commits over all VCS roots of the build. The roots themselves are not
// stored, so a list cannot be split by repository.
type buildCommits struct {
	Count int
	First string // oldest commit, short hex
	Last  string // newest commit, short hex

	changes []string // the stored list, newest first; only filled by fetchChangeLists
}

// commitIndex maps the id of an installer row (an installer build, or a build that carries its own
// changes) to its commits.
type commitIndex map[uint32]buildCommits

// of returns the commits of a build: those of the installer it tested, else its own.
func (idx commitIndex) of(buildID, installerID uint32) (buildCommits, bool) {
	if c, ok := idx[installerID]; ok && installerID != 0 && c.Count > 0 {
		return c, true
	}
	c, ok := idx[buildID]
	return c, ok && c.Count > 0
}

func (idx commitIndex) ofPoint(p buildPoint) (buildCommits, bool) {
	return idx.of(p.BuildID, p.InstallerID)
}

func shortCommit(change string) string {
	commit, ok := installer.DecodeCommit(change)
	if !ok {
		return change
	}
	return commit[:min(len(commit), shortCommitLen)]
}

// commitKeys collects the installer-row ids under which the commits of the given builds can be stored.
func commitKeys(points []buildPoint) []uint32 {
	ids := make([]uint32, 0, len(points)*2)
	for _, p := range points {
		ids = append(ids, p.BuildID)
		if p.InstallerID != 0 {
			ids = append(ids, p.InstallerID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// fetchCommits reads the change lists of the given installer rows of one database. With full=false
// only their length and both ends are read, which is all a table of builds needs and stays small for
// builds with thousands of commits.
func (s *service) fetchCommits(ctx context.Context, db string, ids []uint32, full bool) (commitIndex, error) {
	out := make(commitIndex, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if err := sql_util.ValidateIdentifier("database", db); err != nil {
		return nil, err
	}
	// arraySlice instead of changes[1]: the element of an empty FixedString array is 27 zero bytes.
	list := "arrayMap(c -> toString(c), arrayConcat(arraySlice(changes, 1, 1), arraySlice(changes, -1, 1)))"
	if full {
		list = "arrayMap(c -> toString(c), changes)"
	}
	rows, err := s.db.Query(ctx, fmt.Sprintf("select id, toUInt32(length(changes)) as commit_count, %s as commit_list "+
		"from %s.installer where id in ?", list, db), ids)
	if err != nil {
		return nil, fmt.Errorf("query %s.installer: %w", db, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, count uint32
		var changes []string
		if err := rows.Scan(&id, &count, &changes); err != nil {
			return nil, fmt.Errorf("scan %s.installer: %w", db, err)
		}
		if len(changes) == 0 || int(count) <= out[id].Count {
			continue
		}
		c := buildCommits{Count: int(count)}
		c.First, c.Last = commitRange(changes)
		if full {
			c.changes = changes
		}
		out[id] = c
	}
	return out, rows.Err()
}

// fetchCommitsOf reads the commits of the given builds, each from the installer table of its own
// database. TeamCity build ids are unique over all databases, so one index holds them all.
func (s *service) fetchCommitsOf(ctx context.Context, points []buildPoint, full bool) (commitIndex, error) {
	byDatabase := make(map[string][]buildPoint)
	var databases []string
	for _, p := range points {
		if _, ok := byDatabase[p.Database]; !ok {
			databases = append(databases, p.Database)
		}
		byDatabase[p.Database] = append(byDatabase[p.Database], p)
	}
	out := make(commitIndex, len(points))
	for _, db := range databases {
		commits, err := s.fetchCommits(ctx, db, commitKeys(byDatabase[db]), full)
		if err != nil {
			return nil, err
		}
		maps.Copy(out, commits)
	}
	return out, nil
}

// commitDelta describes the commits between two builds of a lane.
type commitDelta struct {
	Range      string `json:"range,omitempty"       jsonschema:"Argument for git log: <last commit of the earlier build>..<last commit of the later build>"`
	NewCommits *int   `json:"new_commits,omitempty" jsonschema:"Commits the later build has and the earlier one lacks, as far as the stored change lists tell"`
	Basis      string `json:"basis"                 jsonschema:"How range and new_commits were derived, and what they do not cover"`
}

// commitsBetween derives what the later of two builds added over the earlier one. The stored change
// list of a build is what TeamCity attributes to it — the commits since the previous build of its own
// configuration — so it is not the difference between two arbitrary builds; this is the closest the
// stored data gets to that difference.
func commitsBetween(earlier, later buildCommits, earlierKnown, laterKnown bool) *commitDelta {
	count := func(n int) *int { return &n }
	switch {
	case !laterKnown:
		return &commitDelta{Basis: "no commits are stored for the later build"}
	case !earlierKnown:
		return &commitDelta{
			Range:      later.First + "^.." + later.Last,
			NewCommits: count(later.Count),
			Basis: "no commits are stored for the earlier build, so this is the later build's own change list " +
				"(its commits since the previous build of its TeamCity configuration), which can be wider or narrower than the real difference",
		}
	case earlier.Last == later.Last:
		return &commitDelta{NewCommits: count(0), Basis: "same revision: both builds end at the same commit, so any difference in value is not a code change"}
	}
	delta := &commitDelta{Range: earlier.Last + ".." + later.Last}
	if len(earlier.changes) > 0 && len(later.changes) > 0 {
		if i := slices.Index(later.changes, earlier.changes[0]); i >= 0 {
			delta.NewCommits = count(i)
			delta.Basis = "exact: the earlier build's last commit is inside the later build's change list, and this many commits come after it"
			return delta
		}
		delta.NewCommits = count(later.Count)
		delta.Basis = "at least: the earlier build's last commit is not in the later build's change list, so builds in between " +
			"added commits that are not counted here; git log <range> lists them all"
		return delta
	}
	delta.Basis = "git log <range> lists the commits; the stored lists were not compared"
	return delta
}

func quoteJoin(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(quoted, ", ")
}
