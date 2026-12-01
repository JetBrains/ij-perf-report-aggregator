package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const listBuildsDescription = "The builds of a project around a build or a date as a table: per lane (machine group + mode), oldest first, " +
	"each build with its value, machine, and the first and last commit of its change list. Use it to bisect on the history without new runs " +
	"(find the last build at the old level and the first at the new one, then `git log <last_commit of the first>..<last_commit of the second>`), " +
	"and to map several builds to machines and commits at once instead of calling get_build per build. " +
	"Pass project and metric_name, and tc_build_id (the lane of that build is shown) or date. " +
	"same_revision_only=true lists instead every build of the project that ran the same revision as tc_build_id, on any machine, " +
	"within 3 days of it unless days says otherwise: the ones in the same lane are free controls for run-to-run noise. " +
	"For the verdict on a step call check_step, not this."

type listBuildsInput struct {
	Project          string `json:"project"                      jsonschema:"Project name, exact match"`
	MetricName       string `json:"metric_name"                  jsonschema:"Metric name, exact match: the value column"`
	BuildID          int64  `json:"tc_build_id,omitempty"        jsonschema:"Build to centre the table on. Its lane is shown unless all_lanes or a lane filter says otherwise."`
	Date             string `json:"date,omitempty"               jsonschema:"Date (2026-09-24) or date and time (2026-09-24 03:59:38) to centre the table on, when no build is known. Every lane is shown."`
	Before           int    `json:"before,omitempty"             jsonschema:"Builds listed before the centre, per lane (default 10, max 60)"`
	After            int    `json:"after,omitempty"              jsonschema:"Builds listed after the centre, per lane (default 10, max 60)"`
	SameRevisionOnly bool   `json:"same_revision_only,omitempty" jsonschema:"With tc_build_id: list only the builds whose change list ends at the same commit as that build, in every lane"`
	AllLanes         bool   `json:"all_lanes,omitempty"          jsonschema:"With tc_build_id: show every lane of the project, not only the lane of the build"`
	Branch           string `json:"branch,omitempty"             jsonschema:"Branch. Omitted: the branch of tc_build_id, or master."`
	MachineGroup     string `json:"machine_group,omitempty"      jsonschema:"Only this machine group (a machine_group value of a result)"`
	Machine          string `json:"machine,omitempty"            jsonschema:"Only machines matching this LIKE pattern or exact agent name"`
	Mode             string `json:"mode,omitempty"               jsonschema:"Only this test mode; \"default\" selects the runs without a mode"`
	BuildType        string `json:"build_type,omitempty"         jsonschema:"Only this TeamCity build configuration (LIKE pattern allowed)"`
	Days             int    `json:"days,omitempty"               jsonschema:"How many days before and after the centre to search (default 30, or 3 with same_revision_only; max 365)"`
	Database         string `json:"database,omitempty"           jsonschema:"Optional database to restrict the scan to"`
	Table            string `json:"table,omitempty"              jsonschema:"Optional table to restrict the scan to"`
}

type buildLane struct {
	Database      string     `json:"database"`
	Table         string     `json:"table"`
	MachineGroup  string     `json:"machine_group"`
	Mode          string     `json:"mode"`
	OS            string     `json:"os,omitempty"`
	BuildType     string     `json:"build_type,omitempty"   jsonschema:"TeamCity build configuration of every build of the lane; given per build when they differ"`
	Builds        []buildRow `json:"builds"                 jsonschema:"Oldest first"`
	OlderNotShown int        `json:"older_builds_not_shown" jsonschema:"Builds of this lane inside the searched days that precede the first row; raise before to see them"`
	NewerNotShown int        `json:"newer_builds_not_shown" jsonschema:"Builds of this lane inside the searched days that follow the last row; raise after to see them"`
}

type listBuildsOutput struct {
	Project    string      `json:"project"`
	MetricName string      `json:"metric_name"`
	Branch     string      `json:"branch"`
	Centre     string      `json:"centre"          jsonschema:"What the table is centred on"`
	Lanes      []buildLane `json:"lanes"           jsonschema:"One table per machine group and mode"`
	Count      int         `json:"count"           jsonschema:"Builds listed over all lanes"`
	HowToRead  []string    `json:"how_to_read"`
	Notes      []string    `json:"notes,omitempty" jsonschema:"Read these before drawing conclusions: they say what was cut or could not be resolved"`
}

var listBuildsLegend = []string{
	"Each lane is one machine group and test mode; values of different lanes are not comparable. Builds are oldest first by generated_time.",
	"first_commit and last_commit are the ends of the change list TeamCity stored for the build (all VCS roots in one list); last_commit is the revision it ran. " +
		"Two rows with the same last_commit ran the same code. The commits between an earlier row A and a later row B are `git log A.last_commit..B.last_commit` " +
		"(check that both are in the same repository: `git merge-base --is-ancestor A B`).",
}

// maxListedBuilds keeps the table under the output limit of a tool call: a row is about 220 characters.
const maxListedBuilds = 60

func (s *service) listBuilds(ctx context.Context, _ *sdk.CallToolRequest, in listBuildsInput) (*sdk.CallToolResult, listBuildsOutput, error) {
	fail := failWith[listBuildsOutput]
	switch {
	case in.Project == "":
		return fail(errors.New("project is required"))
	case in.MetricName == "":
		return fail(errors.New("metric_name is required"))
	case in.BuildID <= 0 && in.Date == "":
		return fail(errors.New("pass tc_build_id or date: the table is centred on a build or a point in time"))
	case in.SameRevisionOnly && in.BuildID <= 0:
		return fail(errors.New("same_revision_only needs tc_build_id: the build whose revision to look for"))
	}
	filter := laneFilter{Machine: in.Machine, MachineGroup: in.MachineGroup, Mode: in.Mode, BuildType: in.BuildType}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return fail(err)
	}
	before := min(max(cmp.Or(in.Before, 10), 0), 60)
	after := min(max(cmp.Or(in.After, 10), 0), 60)
	days := min(max(cmp.Or(in.Days, 30), 1), 365)
	if in.SameRevisionOnly && in.Days == 0 {
		// Builds of one revision run within days of each other, and every build of the window costs
		// a commit lookup: the window is as wide as the same-revision control of check_step.
		days = revisionDays
	}

	out := listBuildsOutput{Project: in.Project, MetricName: in.MetricName, Branch: cmp.Or(in.Branch, defaultBranch), HowToRead: listBuildsLegend, Lanes: []buildLane{}}
	var centre *locatedBuild
	query := seriesQuery{project: in.Project, metric: in.MetricName, filter: filter}
	if in.BuildID > 0 {
		located, err := s.locateBuild(ctx, tables, in.Project, in.BuildID)
		if err != nil {
			return fail(err)
		}
		centre = &located
		out.Branch = cmp.Or(in.Branch, located.Branch)
		out.Centre = fmt.Sprintf("build %d (%s, %s, %s)", located.BuildID, located.Time, located.lane(), located.Machine)
		tables = tablesOf(tables, located.Database, located.Table)
		query.window = timeWindow{center: located.Time, daysBefore: days, daysAfter: days}
		// The lane of the build is the default; an explicit filter or all_lanes widens it.
		if filter.empty() && !in.AllLanes && !in.SameRevisionOnly {
			query.filter = laneFilter{MachineGroup: located.Group}
			if len(tables) > 0 && tables[0].HasMode {
				query.filter.Mode = located.Mode
			}
		}
	} else {
		stamp, err := parseStamp("date", in.Date, false)
		if err != nil {
			return fail(err)
		}
		out.Centre = stamp
		query.window = timeWindow{center: stamp, daysBefore: days, daysAfter: days}
	}
	query.branch = out.Branch
	if tables, err = query.filter.tables(tables); err != nil {
		return fail(err)
	}
	if centre == nil {
		// Without a build nothing says which table holds the project, and the series query joins
		// the measures of every table it is given: ask first, which reads no measures.
		if tables, err = s.projectTables(ctx, tables, query); err != nil {
			return fail(fmt.Errorf("list_builds: %w", err))
		}
	}

	points, capped, err := s.fetchSeries(ctx, tables, query)
	if err != nil {
		return fail(fmt.Errorf("list_builds: %w", err))
	}
	if len(points) == 0 {
		return fail(s.noSeriesError(ctx, tables, query))
	}
	if capped {
		out.Notes = append(out.Notes, fmt.Sprintf("the searched days hold more than %d measurements; the ones nearest to the centre were used. Narrow with days, machine_group or mode.", maxSeriesRows))
	}

	lanes := groupLanes(points)
	if centre != nil {
		// The lane of the centre build first.
		lanes = moveLaneFirst(lanes, slices.IndexFunc(lanes, func(l *lane) bool { return l.laneKey == centre.lane() }))
	}
	if in.SameRevisionOnly {
		return s.sameRevisionBuilds(ctx, out, lanes, points, *centre, days)
	}

	if perLane := (before + after + 1) * len(lanes); perLane > maxListedBuilds {
		side := max((maxListedBuilds/len(lanes)-1)/2, 2)
		before, after = min(before, side), min(after, side)
		out.Notes = append(out.Notes, fmt.Sprintf("%d lanes match, so each shows at most %d builds before and %d after the centre to keep the answer small; "+
			"pass machine_group and mode for a longer table of one lane", len(lanes), before, after))
	}
	type span struct {
		lane   *lane
		lo, hi int
	}
	var spans []span
	var shown []buildPoint
	for _, l := range lanes {
		if len(spans)*(before+after+1) >= maxListedBuilds {
			out.Notes = append(out.Notes, fmt.Sprintf("lane %s (%d builds) is not shown: the answer is full", l.laneKey, len(l.points)))
			continue
		}
		at := l.firstAtOrAfter(query.window.center)
		if centre != nil {
			if i := l.indexOf(centre.BuildID); i >= 0 {
				at = i
			}
		}
		sp := span{lane: l, lo: max(0, at-before), hi: min(len(l.points), at+after+1)}
		spans = append(spans, sp)
		shown = append(shown, l.points[sp.lo:sp.hi]...)
	}

	commits, err := s.fetchCommitsOf(ctx, shown, nil)
	if err != nil {
		commits = commitIndex{}
		out.Notes = append(out.Notes, fmt.Sprintf("the commit lookup failed (%v): first_commit/last_commit are unknown, not absent", err))
	}
	var centreCommit string
	if centre != nil {
		if c, ok := commits.of(centre.BuildID, centre.InstallerID); ok {
			centreCommit = c.Last
		}
	}
	for _, sp := range spans {
		table := newBuildLane(sp.lane, sp.lane.points[sp.lo:sp.hi], commits)
		table.OlderNotShown, table.NewerNotShown = sp.lo, len(sp.lane.points)-sp.hi
		for i := range table.Builds {
			row := &table.Builds[i]
			switch {
			case centre != nil && row.BuildID == centre.BuildID:
				row.Mark = "centre build"
			case centreCommit != "" && row.LastCommit == centreCommit:
				row.Mark = "same revision as the centre build"
			}
		}
		out.Lanes = append(out.Lanes, table)
		out.Count += len(table.Builds)
	}
	if !slices.ContainsFunc(shown, func(p buildPoint) bool { _, ok := commits.ofPoint(p); return ok }) && err == nil {
		out.Notes = append(out.Notes, "no commits are stored for any of these builds, so they cannot be mapped to revisions here")
	}
	return nil, out, nil
}

// projectTables narrows the tables to the ones that hold a run of the project of the query in its
// window and on its branch. It reads no measures, so it costs far less than the series query that
// would otherwise run over every table. No table at all is an error that names similar projects.
func (s *service) projectTables(ctx context.Context, tables []tableRef, q seriesQuery) ([]tableRef, error) {
	if len(tables) < 2 {
		return tables, nil
	}
	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select ? as db_name, ? as table_name from %s.%s where project = ?", r.Database, r.Table)
		args := q.window.appendSQL(&sb, []any{r.Database, r.Table, q.project})
		if q.branch != "" {
			sb.WriteString(" and branch = ?")
			args = append(args, q.branch)
		}
		sb.WriteString(" limit 1")
		return sb.String(), args
	}
	innerSQL, args := buildUnion(tables, perTable)
	rows, err := s.db.Query(ctx, "select db_name, table_name from ("+innerSQL+") as u", args...)
	if err != nil {
		return nil, fmt.Errorf("find the tables of the project: %w", err)
	}
	defer rows.Close()
	var out []tableRef
	for rows.Next() {
		var database, table string
		if err := rows.Scan(&database, &table); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		out = append(out, tablesOf(tables, database, table)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	if len(out) > 0 {
		return out, nil
	}
	msg := fmt.Sprintf("project=%q has no run on branch=%q within %s in any of %d table(s): %s. The project must match exactly",
		q.project, q.branch, q.window.describe(), len(tables), scannedTables(tables))
	if similar := s.similarProjects(ctx, tables, q.project, q.window); len(similar) > 0 {
		msg += "; projects with a similar name: " + quoteJoin(similar)
	} else {
		msg += "; find it with list_projects(project_contains=...)"
	}
	return nil, errors.New(msg)
}

// newBuildLane renders the given builds of a lane as a table.
func newBuildLane(l *lane, points []buildPoint, commits commitIndex) buildLane {
	table := buildLane{Database: l.Database, Table: l.Table, MachineGroup: l.Group, Mode: l.Mode, Builds: make([]buildRow, 0, len(points))}
	if len(points) > 0 {
		table.OS = machineOS(points[0].Machine, l.Group)
	}
	mixedTypes := slices.ContainsFunc(points, func(p buildPoint) bool { return p.BuildType != points[0].BuildType })
	if !mixedTypes && len(points) > 0 {
		table.BuildType = points[0].BuildType
	}
	for _, p := range points {
		table.Builds = append(table.Builds, newBuildRow(p, commits, mixedTypes))
	}
	return table
}

// sameRevisionBuilds answers same_revision_only: the builds of every lane that end at the commit of
// the centre build, among the builds within `days` days of it.
func (s *service) sameRevisionBuilds(ctx context.Context, out listBuildsOutput, lanes []*lane, points []buildPoint, centre locatedBuild, days int) (*sdk.CallToolResult, listBuildsOutput, error) {
	commits, err := s.fetchCommitsOf(ctx, points, nil)
	if err != nil {
		return nil, listBuildsOutput{}, fmt.Errorf("list_builds: commit lookup: %w", err)
	}
	own, ok := commits.of(centre.BuildID, centre.InstallerID)
	if !ok {
		return nil, listBuildsOutput{}, fmt.Errorf("no commits are stored for build %d, so the builds of its revision cannot be found; "+
			"compare it with its neighbours in list_builds without same_revision_only instead", centre.BuildID)
	}
	out.Centre += ", revision " + own.Last
	for _, l := range lanes {
		var same []buildPoint
		for _, p := range l.points {
			if c, known := commits.ofPoint(p); known && c.Last == own.Last {
				same = append(same, p)
			}
		}
		if len(same) == 0 {
			continue
		}
		if out.Count+len(same) > maxListedBuilds {
			out.Notes = append(out.Notes, fmt.Sprintf("lane %s holds %d more build(s) of this revision that are not shown: the answer is full", l.laneKey, len(same)))
			continue
		}
		table := newBuildLane(l, same, commits)
		for i := range table.Builds {
			if table.Builds[i].BuildID == centre.BuildID {
				table.Builds[i].Mark = "centre build"
			}
		}
		out.Lanes = append(out.Lanes, table)
		out.Count += len(same)
	}
	lanesWithTwins := 0
	if len(out.Lanes) > 0 && out.Lanes[0].MachineGroup == centre.Group && out.Lanes[0].Mode == centre.Mode {
		lanesWithTwins = len(out.Lanes[0].Builds) - 1
	}
	out.Notes = append(out.Notes, fmt.Sprintf("%d build(s) of this project end at commit %s within %d day(s) of build %d, %d of them in its lane besides itself. "+
		"Only builds of the same lane measure run-to-run noise; the others ran the same code on other machines or modes.",
		out.Count, own.Last, days, centre.BuildID, max(lanesWithTwins, 0)))
	if strings.TrimSpace(own.Last) != "" && out.Count <= 1 {
		out.Notes = append(out.Notes, "no twin build was found; raise days, or use check_step, whose before window measures the noise of the lane")
	}
	return nil, out, nil
}
