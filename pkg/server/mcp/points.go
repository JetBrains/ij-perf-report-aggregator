package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
)

// pointRuns reads the runs of a chart point by build id: one value per build of the series on the machine.
func (s *service) pointRuns(ctx context.Context, q incidents.PointQuery) (map[uint64]incidents.PointRun, error) {
	if len(q.BuildIDs) == 0 {
		return map[uint64]incidents.PointRun{}, nil
	}
	tables, err := s.resolveTables(ctx, q.DB, q.Table)
	if err != nil {
		return nil, err
	}
	table := tables[0]
	if !table.HasBuildType {
		return nil, fmt.Errorf("%s.%s has no tc_build_type", table.Database, table.Table)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(q.BuildIDs)), ",")
	var sb strings.Builder
	fmt.Fprintf(&sb, "select toInt64(toUnixTimestamp(generated_time)) as ts, tc_build_id as build_id, toFloat64(m_value) as value, "+
		"toString(tc_build_type) as build_type, %s from %s.%s array join `measures.name` as m_name, `measures.value` as m_value "+
		"where project = ? and has(`measures.name`, ?) and m_name = ? and branch = ? and machine = ? and tc_build_id in (%s)",
		buildComponentsColumns(table), table.Database, table.Table, placeholders)
	args := []any{q.Project, q.Metric, q.Metric, q.Branch, q.Machine}
	for _, id := range q.BuildIDs {
		args = append(args, uint32(id))
	}
	if table.HasMode {
		sb.WriteString(" and mode = ?")
		args = append(args, modeValue(q.Mode))
	}
	sb.WriteString(" order by ts limit 1 by build_id")
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("query %s.%s: %w", table.Database, table.Table, err)
	}
	defer rows.Close()
	out := make(map[uint64]incidents.PointRun, len(q.BuildIDs))
	for rows.Next() {
		var ts int64
		var buildID uint32
		var value float64
		var buildType string
		var bc1, bc2, bc3 uint16
		if err := rows.Scan(&ts, &buildID, &value, &buildType, &bc1, &bc2, &bc3); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		out[uint64(buildID)] = incidents.PointRun{
			BuildID: uint64(buildID), BuildNumber: formatBuildNumber(bc1, bc2, bc3), BuildType: buildType,
			ObservedAt: time.Unix(ts, 0).UTC(), Value: value,
		}
	}
	return out, rows.Err()
}

// maxLanes bounds the distinct lanes a chart's markers ask about: every run of an AWS pool is another agent.
const maxLanes = 5000

// chartLanes lists the distinct (project, branch, machine, mode, build type) of projects since a time.
func (s *service) chartLanes(ctx context.Context, db, table string, projects []string, since time.Time) ([]incidents.ChartLane, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	tables, err := s.resolveTables(ctx, db, table)
	if err != nil {
		return nil, err
	}
	ref := tables[0]
	if !ref.HasBuildType {
		return nil, fmt.Errorf("%s.%s has no tc_build_type", ref.Database, ref.Table)
	}
	mode := "''"
	if ref.HasMode {
		mode = "toString(mode)"
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(projects)), ",")
	query := fmt.Sprintf("select distinct toString(project), toString(branch), toString(machine), %s, toString(tc_build_type) from %s.%s "+
		"where project in (%s) and generated_time > toDateTime(?) limit %d", mode, ref.Database, ref.Table, placeholders, maxLanes)
	args := make([]any, 0, len(projects)+1)
	for _, project := range projects {
		args = append(args, project)
	}
	args = append(args, since.Unix())
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query %s.%s: %w", ref.Database, ref.Table, err)
	}
	defer rows.Close()
	var lanes []incidents.ChartLane
	for rows.Next() {
		var lane incidents.ChartLane
		if err := rows.Scan(&lane.Project, &lane.Branch, &lane.Machine, &lane.Mode, &lane.BuildType); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		lanes = append(lanes, lane)
	}
	return lanes, rows.Err()
}
