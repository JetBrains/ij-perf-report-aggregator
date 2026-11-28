package mcp

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const listProjectsDescription = "List the projects (tests) that produced data in the lookback window, over every table unless database/table " +
	"narrow it. Use project_contains to find a project by a part of its name, case-insensitive (e.g. \"findUsages\") — a guessed full name " +
	"usually matches nothing; project_pattern takes a SQL LIKE pattern. An empty answer suggests projects with a similar name. " +
	"Each row is tagged with database/table. To find the sibling tests of a regression use compare_siblings instead."

type listProjectsInput struct {
	Branch          string `json:"branch,omitempty"           jsonschema:"Branch filter (default: master)"`
	Machine         string `json:"machine,omitempty"          jsonschema:"Optional machine LIKE pattern"`
	ProjectContains string `json:"project_contains,omitempty" jsonschema:"Optional text the project name must contain, case-insensitive. The easy way to find a project when the exact name is unknown."`
	ProjectPattern  string `json:"project_pattern,omitempty"  jsonschema:"Optional SQL LIKE pattern to narrow project names, e.g. 'intellij_commit/findUsages/%'"`
	Database        string `json:"database,omitempty"         jsonschema:"Optional database to restrict the scan to"`
	Table           string `json:"table,omitempty"            jsonschema:"Optional table to restrict the scan to"`
	Days            int    `json:"days,omitempty"             jsonschema:"Lookback window in days (default 30, max 365)"`
	Limit           int    `json:"limit,omitempty"            jsonschema:"Max number of (database, table, project) tuples to return (default 500, max 5000); the answer is also cut at about 20 KB"`
}

type projectRow struct {
	Database string `json:"database"`
	Table    string `json:"table"`
	Project  string `json:"project"`
}

type listProjectsOutput struct {
	Rows  []projectRow `json:"rows"`
	Count int          `json:"count"`
	Notes []string     `json:"notes,omitempty" jsonschema:"Read these before drawing conclusions: they say why the result is empty or partial. Missing when the answer is complete."`
}

func (s *service) listProjects(ctx context.Context, _ *sdk.CallToolRequest, in listProjectsInput) (*sdk.CallToolResult, listProjectsOutput, error) {
	if in.Branch == "" {
		in.Branch = defaultBranch
	}
	tables, err := s.resolveTables(ctx, in.Database, in.Table)
	if err != nil {
		return nil, listProjectsOutput{}, err
	}
	days := min(max(cmp.Or(in.Days, 30), 1), 365)
	limit := min(max(cmp.Or(in.Limit, 500), 1), 5000)

	perTable := func(r tableRef) (string, []any) {
		var sb strings.Builder
		fmt.Fprintf(&sb, "select distinct ? as db_name, ? as table_name, project as project_name from %s.%s where generated_time > subtractDays(now(), ?)",
			r.Database, r.Table)
		args := []any{r.Database, r.Table, days}
		args = appendBranchMachine(&sb, args, in.Branch, in.Machine)
		if in.ProjectPattern != "" {
			sb.WriteString(" and project like ?")
			args = append(args, in.ProjectPattern)
		}
		if in.ProjectContains != "" {
			sb.WriteString(" and positionCaseInsensitive(project, ?) > 0")
			args = append(args, in.ProjectContains)
		}
		return sb.String(), args
	}

	innerSQL, args := buildUnion(tables, perTable)
	sql := "select db_name, table_name, project_name from (" + innerSQL + ") as u order by db_name, table_name, project_name limit ?"
	args = append(args, limit)

	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, listProjectsOutput{}, fmt.Errorf("list_projects: %w", err)
	}
	defer rows.Close()

	out := listProjectsOutput{Rows: make([]projectRow, 0, 64)}
	bytes, sizeCut := 0, false
	for rows.Next() {
		var r projectRow
		if err := rows.Scan(&r.Database, &r.Table, &r.Project); err != nil {
			return nil, listProjectsOutput{}, fmt.Errorf("scan: %w", err)
		}
		if bytes += 40 + len(r.Database) + len(r.Table) + len(r.Project); bytes > rowsByteBudget {
			sizeCut = true
			break
		}
		out.Rows = append(out.Rows, r)
	}
	if err := rows.Err(); err != nil {
		return nil, listProjectsOutput{}, fmt.Errorf("rows: %w", err)
	}
	out.Count = len(out.Rows)
	if out.Count == 0 {
		filters := []string{fmt.Sprintf("branch=%q", in.Branch), fmt.Sprintf("last %dd", days)}
		if in.ProjectPattern != "" {
			filters = append(filters, fmt.Sprintf("project_pattern=%q", in.ProjectPattern))
		}
		if in.ProjectContains != "" {
			filters = append(filters, fmt.Sprintf("project_contains=%q", in.ProjectContains))
		}
		if in.Machine != "" {
			filters = append(filters, fmt.Sprintf("machine=%q", in.Machine))
		}
		out.Notes = append(out.Notes, noRowsNote("project", filters, tables))
		if guess := cmp.Or(in.ProjectContains, in.ProjectPattern); guess != "" {
			if similar := s.similarProjects(ctx, tables, guess, timeWindow{days: days}); len(similar) > 0 {
				out.Notes = append(out.Notes, "projects with a similar name (any branch and machine): "+quoteJoin(similar))
			}
		}
	}
	if sizeCut {
		out.Notes = append(out.Notes, fmt.Sprintf("TRUNCATED at %d rows to keep the answer small; more projects match. Narrow the list with project_contains, database or table.", out.Count))
	} else if note := truncatedNote(out.Count, limit); note != "" {
		out.Notes = append(out.Notes, note)
	}
	return nil, out, nil
}
