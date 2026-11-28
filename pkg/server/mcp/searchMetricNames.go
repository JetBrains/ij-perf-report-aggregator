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

const searchMetricNamesDescription = "List the metric names a project recorded in the lookback window, over every table unless database/table " +
	"narrow it. project is required and must match exactly (find it with list_projects(project_contains=...)). A project can record hundreds " +
	"of metrics: pass name_contains with a part of the name, case-insensitive (e.g. \"firstElementShown\"), or name_pattern with a SQL LIKE " +
	"pattern. An empty answer suggests the existing names that resemble the one asked for. Each row is tagged with its database and table."

type searchMetricNamesInput struct {
	Project      string `json:"project"                 jsonschema:"Project to look up metric names for (exact match)"`
	NameContains string `json:"name_contains,omitempty" jsonschema:"Optional text the metric name must contain, case-insensitive. The easy way to find a metric or its sub-phases."`
	NamePattern  string `json:"name_pattern,omitempty"  jsonschema:"Optional SQL LIKE pattern (e.g. 'startup%') to narrow metric names"`
	Branch       string `json:"branch,omitempty"        jsonschema:"Branch filter (default: master)"`
	Machine      string `json:"machine,omitempty"       jsonschema:"Optional machine LIKE pattern (e.g. 'intellij-linux-hw-hetzner%')"`
	Database     string `json:"database,omitempty"      jsonschema:"Optional database to restrict the scan to"`
	Table        string `json:"table,omitempty"         jsonschema:"Optional table to restrict the scan to"`
	Days         int    `json:"days,omitempty"          jsonschema:"Lookback window in days (default 30, max 365)"`
	Limit        int    `json:"limit,omitempty"         jsonschema:"Max number of (database, table, name) tuples to return (default 500, max 5000); the answer is also cut at about 20 KB"`
}

type metricNameRow struct {
	Database string `json:"database"`
	Table    string `json:"table"`
	Name     string `json:"name"`
}

type searchMetricNamesOutput struct {
	Rows  []metricNameRow `json:"rows"            jsonschema:"Distinct (database, table, metric name) tuples matching the filters"`
	Count int             `json:"count"`
	Notes []string        `json:"notes,omitempty" jsonschema:"Read these before drawing conclusions: they say why the result is empty or partial. Missing when the answer is complete."`
}

func (s *service) searchMetricNames(ctx context.Context, _ *sdk.CallToolRequest, in searchMetricNamesInput) (*sdk.CallToolResult, searchMetricNamesOutput, error) {
	if in.Project == "" {
		return nil, searchMetricNamesOutput{}, errors.New("project is required")
	}
	if in.Branch == "" {
		in.Branch = defaultBranch
	}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return nil, searchMetricNamesOutput{}, err
	}
	days := min(max(cmp.Or(in.Days, 30), 1), 365)
	limit := min(max(cmp.Or(in.Limit, 500), 1), 5000)

	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select ? as db_name, ? as table_name, arrayJoin(`measures.name`) as metric_name from %s.%s where generated_time > subtractDays(now(), ?) and project = ?",
			r.Database, r.Table)
		args := []any{r.Database, r.Table, days, in.Project}
		args = appendBranchMachine(&sb, args, in.Branch, in.Machine)
		return sb.String(), args
	}

	innerSQL, args := buildUnion(tables, perTable)
	sql := "select distinct db_name, table_name, metric_name from (" + innerSQL + ") as u where 1"
	if in.NamePattern != "" {
		sql += " and metric_name like ?"
		args = append(args, in.NamePattern)
	}
	if in.NameContains != "" {
		sql += " and positionCaseInsensitive(metric_name, ?) > 0"
		args = append(args, in.NameContains)
	}
	sql += " order by db_name, table_name, metric_name limit ?"
	args = append(args, limit)

	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, searchMetricNamesOutput{}, fmt.Errorf("search_metric_names: %w", err)
	}
	defer rows.Close()

	out := searchMetricNamesOutput{Rows: make([]metricNameRow, 0, 64)}
	bytes, sizeCut := 0, false
	for rows.Next() {
		var r metricNameRow
		if err := rows.Scan(&r.Database, &r.Table, &r.Name); err != nil {
			return nil, searchMetricNamesOutput{}, fmt.Errorf("scan: %w", err)
		}
		if bytes += 40 + len(r.Database) + len(r.Table) + len(r.Name); bytes > rowsByteBudget {
			sizeCut = true
			break
		}
		out.Rows = append(out.Rows, r)
	}
	if err := rows.Err(); err != nil {
		return nil, searchMetricNamesOutput{}, fmt.Errorf("rows: %w", err)
	}
	out.Count = len(out.Rows)
	if out.Count == 0 {
		filters := []string{fmt.Sprintf("project=%q", in.Project), fmt.Sprintf("branch=%q", in.Branch), fmt.Sprintf("last %dd", days)}
		if in.NamePattern != "" {
			filters = append(filters, fmt.Sprintf("name_pattern=%q", in.NamePattern))
		}
		if in.NameContains != "" {
			filters = append(filters, fmt.Sprintf("name_contains=%q", in.NameContains))
		}
		if in.Machine != "" {
			filters = append(filters, fmt.Sprintf("machine=%q", in.Machine))
		}
		out.Notes = append(out.Notes, noRowsNote("metric name", filters, tables),
			"the project name must match exactly — check it with list_projects before concluding the project records nothing")
		window := timeWindow{days: days}
		if guess := cmp.Or(in.NameContains, in.NamePattern); guess != "" {
			if similar := s.similarMetrics(ctx, tables, in.Project, guess, window); len(similar) > 0 {
				out.Notes = append(out.Notes, "metrics of this project with a similar name (any branch and machine): "+quoteJoin(similar))
			}
		}
		if len(out.Notes) == 2 {
			if similar := s.similarProjects(ctx, tables, in.Project, window); len(similar) > 0 && !slices.Contains(similar, in.Project) {
				out.Notes = append(out.Notes, "projects with a similar name: "+quoteJoin(similar))
			}
		}
	}
	if sizeCut {
		out.Notes = append(out.Notes, fmt.Sprintf("TRUNCATED at %d names to keep the answer small; more names match. Narrow the list with name_contains.", out.Count))
	} else if note := truncatedNote(out.Count, limit); note != "" {
		out.Notes = append(out.Notes, note)
	}
	return nil, out, nil
}
