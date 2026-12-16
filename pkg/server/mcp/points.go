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
