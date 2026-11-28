package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/machine"
)

// A "lane" is one comparable series of a project and metric: the builds of one machine group in one
// test mode. Values of different lanes are not comparable (another OS, another instance type, the
// split or the monolith IDE), and most perf agents are single-use cloud instances, so neither the
// exact machine nor the unfiltered series is the right unit: the first holds one build, the second
// mixes levels into a "bimodal" series that hides a step. Every tool that reads a history therefore
// reports and filters by lane.

const (
	defaultMode  = "default"
	unknownGroup = "Unknown"
)

// The two rules that turn the name of an unmapped agent into the LIKE pattern of its pool: an AWS
// instance id, or a trailing agent number. The same expressions run in ClickHouse (both are RE2),
// see machineGroupSQL.
const (
	instanceIDPattern  = `^(.*-i-)[0-9a-f]{8,}$`
	agentNumberPattern = `^(.*[^0-9%])[0-9]+$`
)

var (
	instanceIDRegexp  = regexp.MustCompile(instanceIDPattern)
	agentNumberRegexp = regexp.MustCompile(agentNumberPattern) //nolint:gocritic // no \d: the pattern is also a ClickHouse string literal, where a backslash is an escape
)

// machinePool strips the per-instance part of an agent name and returns the LIKE pattern of its
// pool: intellij-linux-performance-aws-i-08aec6c8ee5a71bba gives intellij-linux-performance-aws-i-%.
// A name without such a part is returned as is.
func machinePool(name string) string {
	if m := instanceIDRegexp.FindStringSubmatch(name); m != nil {
		return m[1] + "%"
	}
	if m := agentNumberRegexp.FindStringSubmatch(name); m != nil {
		return m[1] + "%"
	}
	return name
}

// machineGroupOf returns the hardware class of an agent as the dashboards group it (pkg/machine).
// An agent no rule knows gets the LIKE pattern of its pool instead of the shared "Unknown" bucket,
// which would put unrelated new pools into one lane.
func machineGroupOf(name string) string {
	if name == "" {
		return ""
	}
	if group := machine.GroupName(name); group != unknownGroup {
		return group
	}
	return machinePool(name)
}

// machineGroupSQL is machineGroupOf as a ClickHouse expression over a column holding the agent name.
// The rules are long, so callers apply it once, over the union of the tables, not per table.
func machineGroupSQL(column string) string {
	return "if((" + machine.GroupSQLExpr(column) + " as machine_rule_group) = '" + unknownGroup + "', " +
		"replaceRegexpOne(replaceRegexpOne(" + column + ", '" + instanceIDPattern + "', '\\\\1%'), '" +
		agentNumberPattern + "', '\\\\1%'), machine_rule_group)"
}

// machineOS names the operating system of an agent from its name and group. Empty when neither says.
func machineOS(name, group string) string {
	s := strings.ToLower(name + " " + group)
	switch {
	case strings.Contains(s, "windows"):
		return "Windows"
	case strings.Contains(s, "linux"):
		return "Linux"
	case strings.Contains(s, "macos"), strings.Contains(s, "macmini"), strings.Contains(s, "macbook"),
		strings.Contains(s, "mac "), strings.Contains(s, "apple"), strings.Contains(s, "cidr.performance"),
		strings.Contains(s, "-icri-"):
		return "macOS"
	}
	return ""
}

// modeLabel is the mode as callers pass it back in the mode filter: runs without a mode are "default".
func modeLabel(mode string) string {
	return cmp.Or(mode, defaultMode)
}

func modeColumnSQL(r tableRef) string {
	if r.HasMode {
		return "toString(mode)"
	}
	return "''"
}

func buildTypeColumnSQL(r tableRef) string {
	if r.HasBuildType {
		return "toString(tc_build_type)"
	}
	return "''"
}

// laneFilter is the set of filters that select comparable builds.
type laneFilter struct {
	Machine      string // LIKE pattern, exact agent name, or a machine group name
	MachineGroup string // a machine group name, or the LIKE pattern an unmapped pool is labelled with
	Mode         string
	BuildType    string // TeamCity build configuration id, LIKE pattern allowed
}

func (f laneFilter) empty() bool {
	return f == laneFilter{}
}

// describe lists the filters in effect, for notes that say what matched nothing or little.
func (f laneFilter) describe() []string {
	var out []string
	if f.Machine != "" {
		out = append(out, fmt.Sprintf("machine=%q", f.Machine))
	}
	if f.MachineGroup != "" {
		out = append(out, fmt.Sprintf("machine_group=%q", f.MachineGroup))
	}
	if f.Mode != "" {
		out = append(out, fmt.Sprintf("mode=%q", f.Mode))
	}
	if f.BuildType != "" {
		out = append(out, fmt.Sprintf("build_type=%q", f.BuildType))
	}
	return out
}

// tables drops the tables that lack a column the filter needs. The result is a copy: the input can be
// the shared table cache.
func (f laneFilter) tables(tables []tableRef) ([]tableRef, error) {
	out := slices.Clone(tables)
	if f.Mode != "" {
		out = slices.DeleteFunc(out, func(r tableRef) bool { return !r.HasMode })
		if len(out) == 0 {
			return nil, errors.New("mode is set, but no matching table has a mode column")
		}
	}
	if f.BuildType != "" {
		out = slices.DeleteFunc(out, func(r tableRef) bool { return !r.HasBuildType })
		if len(out) == 0 {
			return nil, errors.New("build_type is set, but no matching table has a tc_build_type column")
		}
	}
	return out, nil
}

// appendSQL writes the filter as `and ...` clauses of a query over a report table.
func (f laneFilter) appendSQL(sb *strings.Builder, args []any) []any {
	if f.Machine != "" {
		if machine.IsGroup(f.Machine) {
			args = appendMachineGroupSQL(sb, args, f.Machine)
		} else {
			sb.WriteString(" and machine like ?")
			args = append(args, f.Machine)
		}
	}
	if f.MachineGroup != "" {
		args = appendMachineGroupSQL(sb, args, f.MachineGroup)
	}
	if f.Mode != "" {
		sb.WriteString(" and mode = ?")
		args = append(args, modeValue(f.Mode))
	}
	if f.BuildType != "" {
		sb.WriteString(" and tc_build_type like ?")
		args = append(args, f.BuildType)
	}
	return args
}

// appendMachineGroupSQL selects the agents of a machine group. A value that is not a group of the
// grouping rules is the label of an unmapped pool, which is the LIKE pattern of its agents; a
// mistyped group therefore matches nothing, and the thin-result note lists the real ones.
func appendMachineGroupSQL(sb *strings.Builder, args []any, group string) []any {
	switch predicate := machine.GroupPredicate("machine", group); {
	case !machine.IsGroup(group):
		sb.WriteString(" and machine like ?")
		return append(args, group)
	case predicate != "":
		// Rendered from the grouping rules themselves, which hold no user input.
		sb.WriteString(" and (machine " + predicate + ")")
		return args
	default:
		// Groups defined by a regular expression, and the group of unmapped agents.
		sb.WriteString(" and " + machine.GroupSQLExpr("machine") + " = ?")
		return append(args, group)
	}
}

// laneKey identifies a lane within one (database, table).
type laneKey struct {
	Database, Table string
	Group           string
	Mode            string // modeLabel form
}

func (k laneKey) String() string {
	return cmp.Or(k.Group, "unknown machine") + " / " + k.Mode
}

// laneCount is one line of a lane summary: how many builds a lane holds in a window.
type laneCount struct {
	laneKey

	Builds   int
	Machines int
}

// laneSummary counts the builds of every lane of a project and metric in a window, ignoring the lane
// filters of the caller. It is what a thin or empty answer needs in order to say what to ask instead.
func (s *service) laneSummary(ctx context.Context, tables []tableRef, project, metric, branch string, window timeWindow) ([]laneCount, error) {
	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select ? as db_name, ? as table_name, toString(machine) as machine_name, %s as mode_name, "+
			"tc_build_id as build_id "+
			"from %s.%s where project = ? and has(`measures.name`, ?)",
			modeColumnSQL(r), r.Database, r.Table)
		args := []any{r.Database, r.Table, project, metric}
		args = window.appendSQL(&sb, args)
		if branch != "" {
			sb.WriteString(" and branch = ?")
			args = append(args, branch)
		}
		return sb.String(), args
	}
	innerSQL, args := buildUnion(tables, perTable)
	rows, err := s.db.Query(ctx, "select db_name, table_name, "+machineGroupSQL("machine_name")+" as machine_group, mode_name, "+
		"toUInt32(uniqExact(build_id)) as builds, toUInt32(uniqExact(machine_name)) as machines from ("+innerSQL+") as u "+
		"group by db_name, table_name, machine_group, mode_name order by builds desc limit 20", args...)
	if err != nil {
		return nil, fmt.Errorf("lane summary: %w", err)
	}
	defer rows.Close()
	var out []laneCount
	for rows.Next() {
		var c laneCount
		var builds, machines uint32
		if err := rows.Scan(&c.Database, &c.Table, &c.Group, &c.Mode, &builds, &machines); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		c.Mode = modeLabel(c.Mode)
		c.Builds, c.Machines = int(builds), int(machines)
		out = append(out, c)
	}
	return out, rows.Err()
}

// describeLanes renders a lane summary as one sentence of filters to pass.
func describeLanes(lanes []laneCount) string {
	parts := make([]string, 0, len(lanes))
	for _, l := range lanes {
		parts = append(parts, fmt.Sprintf("machine_group=%q mode=%q (%d builds on %d machines)", l.Group, l.Mode, l.Builds, l.Machines))
	}
	return strings.Join(parts, "; ")
}

// thinBuilds is the number of builds under which a filtered history is too short to judge anything.
const thinBuilds = 5

// thinResultNote explains an answer that holds few or no builds because of the lane filters, and
// names the filters that do have data. Empty when the filters are not the reason.
func (s *service) thinResultNote(ctx context.Context, tables []tableRef, project, metric, branch string, window timeWindow, filter laneFilter, builds int) string {
	if filter.empty() || builds >= thinBuilds {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "FEW BUILDS: only %d build(s) matched %s.", builds, strings.Join(filter.describe(), ", "))
	exact := filter.Machine != "" && !strings.ContainsAny(filter.Machine, "%") && !machine.IsGroup(filter.Machine)
	if exact {
		fmt.Fprintf(&sb, " %q is one agent, and most perf agents are single-use cloud instances that run one build, "+
			"so an exact machine is the wrong filter for a history: use its machine group, machine_group=%q.",
			filter.Machine, machineGroupOf(filter.Machine))
	}
	lanes, err := s.laneSummary(ctx, tables, project, metric, branch, window)
	switch {
	case err != nil:
		// The advice above still stands; the list of lanes is an extra.
	case len(lanes) == 0:
		sb.WriteString(" Without these filters the same window holds no build either, so the filters are not the reason.")
	default:
		sb.WriteString(" The same window without these filters holds: " + describeLanes(lanes) + ". Re-ask with one of them.")
	}
	sb.WriteString(" Do not judge a level or a step from this answer.")
	return sb.String()
}
