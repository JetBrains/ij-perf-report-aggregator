package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	dataQuery "github.com/JetBrains/ij-perf-report-aggregator/pkg/data-query"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const teamCityBaseURL = "https://buildserver.labs.intellij.net"

const getBuildDescription = "Look up one or several TeamCity builds by tc_build_id (tc_build_ids for a list — one call, not one per build). " +
	"The answer is small: branch, build_time, machine, machine_group, os, mode, build_type (the TeamCity build configuration), teamcity_url, " +
	"build_number, tc_installer_build_id, first_commit/last_commit and the number of commits of the build's change list, and project_count " +
	"(how many projects the build measured: the size of its suite; absent when project is passed). Compare machine_group, mode and build_type of two builds before comparing " +
	"their values: a different machine name alone means nothing, most agents are single-use instances. " +
	"Pass project when you know it: the lookup is then much faster and machine/mode are those of that project's run. " +
	"The list of projects is returned only with include_projects=true (narrow it with project_contains). " +
	"first_commit/last_commit are the ends of the change list TeamCity stored for the build, all VCS roots in one list; the commits between two " +
	"builds are `git log <earlier.last_commit>..<later.last_commit>`, not first_commit..last_commit of one build. " +
	"For the builds around a build with their values use list_builds; for a regression start with check_step."

type getBuildInput struct {
	BuildID         int64   `json:"tc_build_id,omitempty"      jsonschema:"TeamCity build id (the tc_build_id of any other result)"`
	BuildIDs        []int64 `json:"tc_build_ids,omitempty"     jsonschema:"Several TeamCity build ids to look up in one call (max 50); the answer then holds one entry per build in builds"`
	Project         string  `json:"project,omitempty"          jsonschema:"Optional project (exact match) the builds are looked up for: faster, and machine/mode/build_type are those of this project's run"`
	IncludeProjects bool    `json:"include_projects,omitempty" jsonschema:"Also list the projects each build produced data for (can be hundreds). Default false."`
	ProjectContains string  `json:"project_contains,omitempty" jsonschema:"With include_projects: only the projects whose name contains this text, case-insensitive"`
	Database        string  `json:"database,omitempty"         jsonschema:"Optional database to restrict the scan to"`
	Table           string  `json:"table,omitempty"            jsonschema:"Optional table to restrict the scan to"`
}

type buildProject struct {
	Database string `json:"database"`
	Table    string `json:"table"`
	Project  string `json:"project"`
}

type buildInfo struct {
	BuildID          int64          `json:"tc_build_id,omitempty"`
	Branch           string         `json:"branch,omitempty"`
	BuildTime        string         `json:"build_time,omitempty"`
	Machine          string         `json:"machine,omitempty"               jsonschema:"Agent of the most recent report of the build"`
	MachineGroup     string         `json:"machine_group,omitempty"         jsonschema:"Hardware class of the agent, as the dashboards group agents; builds of one group are comparable, and it is the value the machine_group filters take"`
	OS               string         `json:"os,omitempty"`
	Machines         []string       `json:"machines,omitempty"              jsonschema:"Present only when the build reported from several agents: all of them (up to 6)"`
	Mode             string         `json:"mode,omitempty"                  jsonschema:"Test mode of the build's runs; \"default\" for runs without a mode. Several modes are joined by a comma."`
	BuildType        string         `json:"build_type,omitempty"            jsonschema:"TeamCity build configuration id. Builds of different configurations can run different suites and are not a baseline for each other."`
	TeamCityURL      string         `json:"teamcity_url,omitempty"`
	BuildNumber      string         `json:"build_number,omitempty"          jsonschema:"Marketing build number, e.g. 261.27258.48 — FUS product_build without the product prefix. Empty for Dev Server runs, which ship no installer."`
	InstallerBuildID uint32         `json:"tc_installer_build_id,omitempty" jsonschema:"TeamCity build id of the installer tested; tc_build_id identifies the perf-test run itself."`
	FirstCommit      string         `json:"first_commit,omitempty"          jsonschema:"Oldest git commit of the build's stored change list (short hex SHA). Empty if no commits are stored; see notes for the reason."`
	LastCommit       string         `json:"last_commit,omitempty"           jsonschema:"Newest git commit of the build's stored change list (short hex SHA): the revision the build ran. Empty if no commits are stored; see notes for the reason."`
	Commits          int            `json:"commits,omitempty"               jsonschema:"Length of the stored change list: the commits TeamCity attributes to this build, over all its VCS roots"`
	ProjectCount     int            `json:"project_count,omitempty"         jsonschema:"Distinct projects the build produced data for: the size of the suite it ran. Absent when project is passed, since the lookup then sees that project only"`
	Projects         []buildProject `json:"projects,omitempty"              jsonschema:"Distinct (database, table, project) tuples of the build. Only with include_projects=true."`
	Count            int            `json:"count,omitempty"                 jsonschema:"Number of entries in projects"`
	Notes            []string       `json:"notes,omitempty"                 jsonschema:"Read these before drawing conclusions: they say which fields above are unknown rather than genuinely absent (a failed lookup, an unlinked installer). Missing when everything was resolved."`
}

type getBuildOutput struct {
	buildInfo

	Builds []buildInfo `json:"builds,omitempty" jsonschema:"One entry per build, in the order asked, when several builds were requested; the fields at the root are then absent"`
}

const (
	maxBuildsPerCall  = 50
	maxBuildProjects  = 150
	maxBuildMachines  = 6
	buildMetadataCols = "db_name, table_name, build_id, branch_name, bld_time, gen_time, machine_name, machine_names, mode_names, " +
		"build_types, bc1, bc2, bc3, inst_id, project_count"
)

// buildRecord is a build while its tables and commits are being put together.
type buildRecord struct {
	buildInfo

	databases   []string
	modes       []string
	lookupNotes []string
}

func (s *service) getBuild(ctx context.Context, _ *sdk.CallToolRequest, in getBuildInput) (*sdk.CallToolResult, getBuildOutput, error) {
	fail := func(err error) (*sdk.CallToolResult, getBuildOutput, error) { return nil, getBuildOutput{}, err }
	requested := in.BuildIDs
	if in.BuildID != 0 || len(requested) == 0 {
		requested = append([]int64{in.BuildID}, requested...)
	}
	var ids []uint32
	for _, id := range requested {
		if id <= 0 || id > int64(^uint32(0)) {
			return fail(errors.New("tc_build_id is required and must be positive"))
		}
		if !slices.Contains(ids, uint32(id)) {
			ids = append(ids, uint32(id))
		}
	}
	if len(ids) > maxBuildsPerCall {
		return fail(fmt.Errorf("%d builds asked, at most %d per call; for the builds around a build use list_builds", len(ids), maxBuildsPerCall))
	}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return fail(err)
	}

	records, err := s.fetchBuildRecords(ctx, tables, ids, in.Project)
	if err != nil {
		return fail(fmt.Errorf("get_build: %w", err))
	}
	// An unknown build id would otherwise answer with a fully shaped object — the id, a working
	// teamcity_url, empty branch/build_time/machine — which no caller can tell apart from a build
	// whose metadata is genuinely blank.
	var missing []string
	for _, id := range ids {
		if _, ok := records[id]; !ok {
			missing = append(missing, fmt.Sprintf("tc_build_id=%d", id))
		}
	}
	if len(missing) == len(ids) {
		what := ""
		if in.Project != "" {
			what = fmt.Sprintf(" for project=%q", in.Project)
		}
		return fail(fmt.Errorf("no data for %s%s in any of %d table(s): %s", strings.Join(missing, ", "), what, len(tables), scannedTables(tables)))
	}

	s.attachCommits(ctx, records)
	if in.IncludeProjects {
		if err := s.attachProjects(ctx, tables, records, ids, in.ProjectContains); err != nil {
			return fail(fmt.Errorf("get_build: projects: %w", err))
		}
	}

	var out getBuildOutput
	for _, id := range ids {
		record, ok := records[id]
		if !ok {
			continue
		}
		info := record.buildInfo
		info.Notes = append(info.Notes, record.lookupNotes...)
		if len(ids) == 1 {
			out.buildInfo = info
			return nil, out, nil
		}
		out.Builds = append(out.Builds, info)
	}
	if len(missing) > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("no data for %s in any of %d table(s): %s", strings.Join(missing, ", "), len(tables), scannedTables(tables)))
	}
	return nil, out, nil
}

// fetchBuildRecords reads one aggregated row per build and table: no project list and no commit
// arrays, which is what used to make a single build cost tens of kilobytes.
func (s *service) fetchBuildRecords(ctx context.Context, tables []tableRef, ids []uint32, project string) (map[uint32]*buildRecord, error) {
	perTable := func(r tableRef) (string, []any) {
		// Fall back to generated_time when build_time is missing (column absent)
		// or unset (epoch-zero — some ingestion paths leave it 0).
		buildTimeExpr := "generated_time"
		if r.HasBuildTime {
			buildTimeExpr = "if(toUnixTimestamp(build_time) = 0, generated_time, build_time)"
		}
		buildComponentsExpr := absentBuildComponentsSQL
		if r.HasBuildComponents {
			buildComponentsExpr = "max(toUInt16" + dataQuery.CorrectedBuildC1 + ") as bc1, max(toUInt16(build_c2)) as bc2, max(toUInt16(build_c3)) as bc3"
		}
		installerIDExpr := "toUInt32(0) as inst_id"
		if r.HasInstallerID {
			installerIDExpr = "toUInt32(max(tc_installer_build_id)) as inst_id"
		}
		var sb strings.Builder
		// The most recent report of the build "wins" for branch, build time and machine.
		fmt.Fprintf(&sb, "select ? as db_name, ? as table_name, tc_build_id as build_id, "+
			"argMax(toString(branch), generated_time) as branch_name, "+
			"toString(argMax(%s, generated_time)) as bld_time, toString(max(generated_time)) as gen_time, "+
			"argMax(toString(machine), generated_time) as machine_name, "+
			"arraySort(groupUniqArray(%d)(toString(machine))) as machine_names, "+
			"arraySort(groupUniqArray(%d)(%s)) as mode_names, arraySort(groupUniqArray(%d)(%s)) as build_types, "+
			"%s, %s, toUInt32(uniqExact(project)) as project_count "+
			"from %s.%s where tc_build_id in ?",
			buildTimeExpr, maxBuildMachines, maxBuildMachines, modeColumnSQL(r), maxBuildMachines, buildTypeColumnSQL(r),
			buildComponentsExpr, installerIDExpr, r.Database, r.Table)
		args := []any{r.Database, r.Table, ids}
		if project != "" {
			sb.WriteString(" and project = ?")
			args = append(args, project)
		}
		sb.WriteString(" group by tc_build_id")
		return sb.String(), args
	}
	innerSQL, args := buildUnion(tables, perTable)
	rows, err := s.db.Query(ctx, "select "+buildMetadataCols+" from ("+innerSQL+") as u order by build_id, gen_time desc", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := make(map[uint32]*buildRecord)
	for rows.Next() {
		var database, table, branch, buildTime, genTime, machineName string
		var buildID, installerID, projectCount uint32
		var machines, modes, buildTypes []string
		var bc1, bc2, bc3 uint16
		if err := rows.Scan(&database, &table, &buildID, &branch, &buildTime, &genTime, &machineName, &machines, &modes,
			&buildTypes, &bc1, &bc2, &bc3, &installerID, &projectCount); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		record, seen := records[buildID]
		if !seen {
			// Rows arrive newest first per build, so the first one carries the root metadata.
			record = &buildRecord{
				BuildID: int64(buildID), Branch: branch, BuildTime: buildTime, Machine: machineName,
				MachineGroup: machineGroupOf(machineName),
				TeamCityURL:  fmt.Sprintf("%s/viewLog.html?buildId=%d", teamCityBaseURL, buildID),
			}
			record.OS = machineOS(machineName, record.MachineGroup)
			records[buildID] = record
		}
		// Only some of a build's tables carry build_c*, an installer link or a build type.
		if record.BuildNumber == "" {
			record.BuildNumber = formatBuildNumber(bc1, bc2, bc3)
		}
		if record.InstallerBuildID == 0 {
			record.InstallerBuildID = installerID
		}
		buildTypes = slices.DeleteFunc(buildTypes, func(t string) bool { return t == "" })
		if record.BuildType == "" {
			record.BuildType = strings.Join(buildTypes, ", ")
		}
		for _, m := range machines {
			if !slices.Contains(record.Machines, m) && len(record.Machines) < maxBuildMachines {
				record.Machines = append(record.Machines, m)
			}
		}
		for _, m := range modes {
			if label := modeLabel(m); !slices.Contains(record.modes, label) {
				record.modes = append(record.modes, label)
			}
		}
		if !slices.Contains(record.databases, database) {
			record.databases = append(record.databases, database)
		}
		// With a project filter the count is always 1 and says nothing about the suite.
		if project == "" {
			record.ProjectCount += int(projectCount)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	for _, record := range records {
		record.Mode = strings.Join(record.modes, ", ")
		if len(record.Machines) < 2 {
			record.Machines = nil
		}
	}
	return records, nil
}

// attachCommits fills first_commit/last_commit from the installer tables: the changes are stored under
// the installer build the run tested, or under the build's own id when it links none (e.g. the tables
// of perfintDev, which have no tc_installer_build_id column).
func (s *service) attachCommits(ctx context.Context, records map[uint32]*buildRecord) {
	byDatabase := make(map[string][]uint32)
	var databases []string
	for id, record := range records {
		for _, db := range record.databases {
			if _, ok := byDatabase[db]; !ok {
				databases = append(databases, db)
			}
			byDatabase[db] = append(byDatabase[db], id)
			if record.InstallerBuildID != 0 {
				byDatabase[db] = append(byDatabase[db], record.InstallerBuildID)
			}
		}
	}
	slices.Sort(databases)
	for _, db := range databases {
		pending := slices.ContainsFunc(byDatabase[db], func(id uint32) bool {
			record, ok := records[id]
			return ok && record.Commits == 0
		})
		if !pending {
			continue
		}
		keys := byDatabase[db]
		slices.Sort(keys)
		commits, err := s.fetchCommits(ctx, db, slices.Compact(keys), false)
		for _, record := range records {
			if record.Commits > 0 || !slices.Contains(record.databases, db) {
				continue
			}
			if err != nil {
				record.lookupNotes = append(record.lookupNotes,
					fmt.Sprintf("commit lookup in %s.installer failed (%v): first_commit/last_commit are unknown, not absent", db, err))
				continue
			}
			if c, ok := commits.of(uint32(record.BuildID), record.InstallerBuildID); ok {
				record.FirstCommit, record.LastCommit, record.Commits = c.First, c.Last, c.Count
			}
		}
	}
	for _, record := range records {
		switch {
		case record.Commits > 0:
			// A lookup that failed in one database does not matter once another one answered.
			record.lookupNotes = nil
		case len(record.lookupNotes) > 0:
		case record.InstallerBuildID == 0:
			record.lookupNotes = append(record.lookupNotes, "no commit range available: this build links no installer and the fallback lookups returned no commits")
		default:
			record.lookupNotes = append(record.lookupNotes, fmt.Sprintf("no commit range available: this build links installer %d, but neither its changes nor the fallback lookups returned commits", record.InstallerBuildID))
		}
	}
}

// attachProjects lists the projects of the builds, capped so that a suite of hundreds of projects
// cannot overflow the answer.
func (s *service) attachProjects(ctx context.Context, tables []tableRef, records map[uint32]*buildRecord, ids []uint32, contains string) error {
	perTable := func(r tableRef) (string, []any) {
		sql := fmt.Sprintf("select distinct ? as db_name, ? as table_name, tc_build_id as build_id, toString(project) as project_name "+
			"from %s.%s where tc_build_id in ?", r.Database, r.Table)
		args := []any{r.Database, r.Table, ids}
		if contains != "" {
			sql += " and positionCaseInsensitive(project, ?) > 0"
			args = append(args, contains)
		}
		return sql, args
	}
	innerSQL, args := buildUnion(tables, perTable)
	rows, err := s.db.Query(ctx, "select db_name, table_name, build_id, project_name from ("+innerSQL+") as u "+
		"order by build_id, db_name, table_name, project_name limit ?", append(args, maxBuildProjects+1)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var p buildProject
		var buildID uint32
		if err := rows.Scan(&p.Database, &p.Table, &buildID, &p.Project); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
		total++
		record, ok := records[buildID]
		if !ok || total > maxBuildProjects {
			continue
		}
		record.Projects = append(record.Projects, p)
		record.Count = len(record.Projects)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("rows: %w", err)
	}
	for _, record := range records {
		switch {
		case total > maxBuildProjects:
			record.lookupNotes = append(record.lookupNotes, fmt.Sprintf("TRUNCATED: only the first %d projects over all builds asked are listed (project_count is the full number). "+
				"Narrow the list with project_contains, or ask for one build at a time.", maxBuildProjects))
		case len(record.Projects) == 0 && contains != "":
			record.lookupNotes = append(record.lookupNotes, fmt.Sprintf("no project of this build contains %q", contains))
		}
	}
	return nil
}

// shortCommitLen matches git's default short SHA length — long enough to be
// unambiguous in IntelliJ-sized repos while keeping LLM token cost low.
const shortCommitLen = 12

// commitRange returns the (oldest, newest) short commit pair from an installer changes array, which is newest-first.
// A value that is not base64 is returned as is, so a switch of the stored format (e.g. to hex) shows up instead of
// silently corrupting the output.
func commitRange(changes []string) (string, string) {
	if len(changes) == 0 {
		return "", ""
	}
	return shortCommit(changes[len(changes)-1]), shortCommit(changes[0])
}
