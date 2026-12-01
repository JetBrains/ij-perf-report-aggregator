package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

var devIdea = tableRef{Database: "perfintDev", Table: "idea", HasMode: true, HasBuildType: true}

// --- lanes ---------------------------------------------------------------------------

func TestMachineGroupOf(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"intellij-linux-performance-aws-i-08aec6c8ee5a71bba":   linuxGroup,
		"intellij-windows-performance-mem-aws-i-0deadbeef0022": windowsGroup,
		"intellij-linux-hw-hetzner-agent-42":                   "linux-blade-hetzner",
		// Agents no rule knows are grouped by the pattern of their pool, not thrown into one "Unknown" lane.
		"brand-new-class-aws-i-00ff00ff00ff00ff0": "brand-new-class-aws-i-%",
		"some-new-hw-agent-17":                    "some-new-hw-agent-%",
		"lonely-agent":                            "lonely-agent",
		"":                                        "",
	}
	for name, want := range cases {
		if got := machineGroupOf(name); got != want {
			t.Errorf("machineGroupOf(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestMachineOS(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, group, want string }{
		{"intellij-linux-performance-aws-i-08aec6c8ee5a71bba", linuxGroup, "Linux"},
		{"intellij-windows-hw-de-unit-1703", "Windows Munich i7-13700, 64 Gb", "Windows"},
		{"intellij-macos-perf-eqx-143291", "Apple M4 Pro (13 vCPU, 64 GB)", "macOS"},
		{"ij-w11u-azr7", "windows-azure", "Windows"},
		{"qodana-aws-cpu-x64-1", "Linux EC2 c5a(d).xlarge (4 vCPU, 8 GB)", "Linux"},
		{"some-agent-1", "some-agent-%", ""},
	}
	for _, c := range cases {
		if got := machineOS(c.name, c.group); got != c.want {
			t.Errorf("machineOS(%q, %q) = %q, want %q", c.name, c.group, got, c.want)
		}
	}
}

// The database must put an agent into the same group as machineGroupOf does, or a daily series
// grouped in SQL and a row list grouped in Go would name one lane differently.
func TestMachineGroupSQL_MirrorsTheGoRules(t *testing.T) {
	t.Parallel()
	sql := machineGroupSQL("machine_name")
	for _, want := range []string{
		"startsWith(machine_name, 'intellij-linux-performance-aws-i-')", "= 'Unknown'",
		"'" + instanceIDPattern + "'", "'" + agentNumberPattern + "'", `'\\1%'`,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("group expression misses %q", want)
		}
	}
	if strings.Contains(sql, "?") {
		t.Error("the expression must hold no '?': the driver would take it for a parameter")
	}
}

func TestLaneFilter_MachineGroupSQL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		filter   laneFilter
		wantSQL  string
		wantArgs []any
	}{
		// A group of the rules: its own prefixes, no parameter.
		{laneFilter{MachineGroup: "linux-blade"}, " and (machine like 'intellij-linux-hw-blade-%')", nil},
		// A group name passed as machine is a group, not a LIKE pattern that matches nothing.
		{laneFilter{Machine: "linux-blade"}, " and (machine like 'intellij-linux-hw-blade-%')", nil},
		// A group defined by a regular expression has no prefix: the rules decide.
		{laneFilter{MachineGroup: "windows-azure"}, "match(machine, 'ij-w.*-azr.*')", []any{"windows-azure"}},
		// The label of an unmapped pool is its LIKE pattern.
		{laneFilter{MachineGroup: "brand-new-class-aws-i-%"}, " and machine like ?", []any{"brand-new-class-aws-i-%"}},
		{
			laneFilter{Machine: "intellij-linux-performance-aws%", Mode: "default", BuildType: "ijplatform_%"},
			" and machine like ? and mode = ? and tc_build_type like ?",
			[]any{"intellij-linux-performance-aws%", "", "ijplatform_%"},
		},
	}
	for _, c := range cases {
		var sb strings.Builder
		args := c.filter.appendSQL(&sb, nil)
		if !strings.Contains(sb.String(), c.wantSQL) {
			t.Errorf("%+v: sql %q misses %q", c.filter, sb.String(), c.wantSQL)
		}
		if !slices.Equal(args, c.wantArgs) {
			t.Errorf("%+v: args %v, want %v", c.filter, args, c.wantArgs)
		}
	}
}

func TestParseStamp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		value string
		end   bool
		want  string
	}{
		{"2026-09-24", false, "2026-09-24 00:00:00"},
		{"2026-09-24", true, "2026-09-25 00:00:00"}, // a `to` date covers its whole day
		{"2026-09-24 03:59:38", false, "2026-09-24 03:59:38"},
		{"2026-09-24T03:59:38", true, "2026-09-24 03:59:39"},
		{"2026-09-24 03:59", false, "2026-09-24 03:59:00"},
		{"", false, ""},
	}
	for _, c := range cases {
		got, err := parseStamp("from", c.value, c.end)
		if err != nil || got != c.want {
			t.Errorf("parseStamp(%q, %v) = %q, %v; want %q", c.value, c.end, got, err, c.want)
		}
	}
	if _, err := parseStamp("from", "last tuesday", false); err == nil || !strings.Contains(err.Error(), "from must be a date") {
		t.Errorf("a bad date must be rejected by name, got %v", err)
	}
}

func TestCommitsBetween(t *testing.T) {
	t.Parallel()
	earlier := buildCommits{Count: 2, First: "a0", Last: "a1", changes: []string{"A1", "A0"}}
	later := buildCommits{Count: 4, First: "a1", Last: "b2", changes: []string{"B2", "B1", "B0", "A1"}}

	if d := commitsBetween(earlier, later, true, true); d.Range != "a1..b2" || *d.NewCommits != 3 || !strings.HasPrefix(d.Basis, "exact") {
		t.Errorf("overlapping lists: %+v", d)
	}
	// The earlier head is not in the later list: builds in between added commits nobody counted.
	apart := buildCommits{Count: 2, First: "c0", Last: "c1", changes: []string{"C1", "C0"}}
	if d := commitsBetween(earlier, apart, true, true); d.Range != "a1..c1" || *d.NewCommits != 2 || !strings.HasPrefix(d.Basis, "at least") {
		t.Errorf("disjoint lists: %+v", d)
	}
	if d := commitsBetween(earlier, earlier, true, true); d.Range != "" || *d.NewCommits != 0 || !strings.Contains(d.Basis, "same revision") {
		t.Errorf("same head: %+v", d)
	}
	// Only the later build has commits: its own change list is all there is, and the basis says so.
	if d := commitsBetween(buildCommits{}, later, false, true); d.Range != "a1^..b2" || !strings.Contains(d.Basis, "no commits are stored for the earlier build") {
		t.Errorf("unknown earlier build: %+v", d)
	}
	if d := commitsBetween(earlier, buildCommits{}, true, false); d.Range != "" || d.NewCommits != nil {
		t.Errorf("unknown later build: %+v", d)
	}
}

// --- search_metric_values: lanes, windows, notices -----------------------------------

func TestSearchMetricValues_RowsCarryMachineAndLane(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{
			valueRow("perfintDev", "idea", "2026-09-24 04:00:00", 1004, 1810, linuxInstance(4), "", "PerfTests_Linux", 5),
			valueRow("perfintDev", "idea", "2026-09-24 03:00:00", 1003, 3010, windowsInstance(3), "", "PerfTests_Windows", 5),
			valueRow("perfintDev", "idea", "2026-09-24 02:00:00", 1002, 905, linuxInstance(2), "split", "PerfTests_Split", 5),
			valueRow("perfintDev", "idea", "2026-09-24 01:00:00", 1001, 1795, linuxInstance(1), "", "PerfTests_Linux_Extra", 5),
			valueRow("perfintDev", "idea", "2026-09-24 00:00:00", 1000, 1805, linuxInstance(0), "", "PerfTests_Linux", 5),
		},
		verify: func(sql string, _ []any) error {
			for _, want := range []string{"toString(machine) as machine_name", "toString(mode) as mode_name", "toString(tc_build_type) as build_type", "count() over ()"} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("sql misses %q: %s", want, sql)
				}
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric}, &out)
	if out.Count != 5 || len(out.Groups) != 3 {
		t.Fatalf("count/groups = %d/%d, want 5/3", out.Count, len(out.Groups))
	}
	// The largest lane first.
	linux := out.Groups[0]
	if linux.MachineGroup != linuxGroup || linux.Mode != "default" || linux.OS != "Linux" || len(linux.Rows) != 3 || linux.Machines != 3 {
		t.Errorf("linux lane = %+v", linux)
	}
	// Two configurations in one lane: each row names its own, the group none.
	if linux.BuildType != "" || linux.Rows[0].BuildType != "PerfTests_Linux" || linux.Rows[1].BuildType != "PerfTests_Linux_Extra" {
		t.Errorf("build types of a mixed lane: group %q, rows %+v", linux.BuildType, linux.Rows)
	}
	if linux.Rows[0].Machine != linuxInstance(4) || linux.Rows[0].BuildID != 1004 {
		t.Errorf("rows must stay newest first and carry the machine: %+v", linux.Rows[0])
	}
	windows, split := out.Groups[1], out.Groups[2]
	if windows.MachineGroup != windowsGroup || windows.OS != "Windows" || windows.BuildType != "PerfTests_Windows" || windows.Rows[0].BuildType != "" {
		t.Errorf("windows lane = %+v", windows)
	}
	if split.MachineGroup != linuxGroup || split.Mode != "split" {
		t.Errorf("split lane = %+v", split)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "3 lanes") || strings.Contains(notes, "TRUNCATED") {
		t.Errorf("notes = %q", notes)
	}
}

// The parameters the analyzer in production passes today must keep their meaning.
func TestSearchMetricValues_OldParametersStillWork(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIde, devIdea}, fakeQueryResult{
		rows: [][]any{{"perfintDev", "idea", linuxGroup, "split", "2026-09-24", uint32(4), 900.0, 880.0, 930.0, uint64(1)}},
		verify: func(sql string, args []any) error {
			for _, want := range []string{
				"from perfintDev.idea array join `measures.name` as m_name, `measures.value` as m_value where project = ? and has(`measures.name`, ?) and m_name = ?",
				"and generated_time > subtractDays(now(), ?)", "and branch = ?", "and machine like ?", "and mode = ?",
				"order by day desc limit ?",
			} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("sql misses %q: %s", want, sql)
				}
			}
			if strings.Contains(sql, "perfintDev.ide ") {
				return errors.New("database/table must restrict the scan")
			}
			want := []any{"perfintDev", "idea", stepProject, stepMetric, stepMetric, 45, "263", "intellij-linux-performance-aws%", "split", 60}
			if !slices.Equal(args, want) {
				return fmt.Errorf("args = %v, want %v", args, want)
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{
		"project": stepProject, "metric_name": stepMetric, "branch": "263", "machine": "intellij-linux-performance-aws%",
		"mode": "split", "database": "perfintDev", "table": "idea", "days": 45, "limit": 60, "aggregate": "daily",
	}, &out)
	if out.Branch != "263" || out.Count != 1 || len(out.Groups) != 1 || len(out.Groups[0].Daily) != 1 {
		t.Fatalf("out = %+v", out)
	}
	if g := out.Groups[0]; g.Database != "perfintDev" || g.Table != "idea" || g.Daily[0].Median != 900 || g.Daily[0].Builds != 4 {
		t.Errorf("group = %+v", g)
	}
}

func TestSearchMetricValues_DailyIsGroupedByLane(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{
			dailyRow(linuxGroup, "", "2026-09-24", 4, 1800, 1760, 1840, 5),
			dailyRow(windowsGroup, "", "2026-09-24", 2, 3000, 2950, 3050, 5),
			dailyRow(linuxGroup, "split", "2026-09-24", 1, 900, 900, 900, 5),
			dailyRow(linuxGroup, "", "2026-09-23", 4, 1795, 1770, 1830, 5),
			dailyRow(windowsGroup, "", "2026-09-23", 2, 3010, 2990, 3030, 5),
		},
		verify: func(sql string, _ []any) error {
			for _, want := range []string{
				"as machine_group, mode_name as mode_group", "startsWith(machine_name, 'intellij-linux-performance-aws-i-')",
				"select distinct db_name, table_name, gen_time, build_id, value, machine_name, mode_name",
				"group by db_name, table_name, machine_group, mode_group, day",
			} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("daily sql misses %q", want)
				}
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "aggregate": "daily"}, &out)
	if len(out.Groups) != 3 || out.Count != 5 {
		t.Fatalf("groups/count = %d/%d", len(out.Groups), out.Count)
	}
	linux := out.Groups[0]
	if linux.MachineGroup != linuxGroup || linux.Mode != "default" || linux.OS != "Linux" || len(linux.Daily) != 2 || linux.Daily[0].Median != 1800 {
		t.Errorf("linux lane = %+v", linux)
	}
	if out.Groups[1].MachineGroup != windowsGroup || out.Groups[2].Mode != "split" {
		t.Errorf("lanes: %+v", out.Groups)
	}
}

func TestSearchMetricValues_GroupByNoneIsThePooledSeries(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{dailyRow("", "", "2026-09-24", 7, 1810, 900, 3050, 1)},
		verify: func(sql string, _ []any) error {
			if !strings.Contains(sql, "'' as machine_group, '' as mode_group") {
				return fmt.Errorf("group_by=none must not split the series: %s", sql)
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "aggregate": "daily", "group_by": "none"}, &out)
	if g := out.Groups[0]; len(out.Groups) != 1 || g.MachineGroup != "" || g.Mode != "" || g.Daily[0].Builds != 7 {
		t.Errorf("pooled group = %+v", out.Groups)
	}
}

func TestSearchMetricValues_GroupByOneDimension(t *testing.T) {
	t.Parallel()
	for groupBy, want := range map[string]string{
		"mode":          "'' as machine_group, mode_name as mode_group",
		"machine_group": "as machine_group, '' as mode_group",
	} {
		cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
			verify: func(sql string, _ []any) error {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("group_by=%s: sql misses %q", groupBy, want)
				}
				return nil
			},
		})
		callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "aggregate": "daily", "group_by": groupBy}, nil)
	}

	cs := newTestClient(t, []tableRef{devIdea})
	res := callTool(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "group_by": "os"}, nil)
	if msg := errorText(t, res); !strings.Contains(msg, "group_by must be") {
		t.Errorf("an unknown group_by must be rejected by name, got %q", msg)
	}
}

func TestSearchMetricValues_MachineGroupFilter(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{valueRow("perfintDev", "idea", "2026-09-24 04:00:00", 1004, 1810, linuxInstance(4), "", "PerfTests_Linux", 1)},
		verify: func(sql string, args []any) error {
			want := " and (machine like 'intellij-linux-performance-aws-i-%' or machine like 'intellij-linux-performance-aws-od-i-%' or machine like 'intellij-linux-performance-aws-lt%')"
			if !strings.Contains(sql, want) {
				return fmt.Errorf("sql misses the predicate of the group: %s", sql)
			}
			if !strings.Contains(sql, "and tc_build_type like ?") || !slices.Contains(args, "PerfTests_Linux") {
				return errors.New("expected the build_type filter")
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{
		"project": stepProject, "metric_name": stepMetric, "machine_group": linuxGroup, "build_type": "PerfTests_Linux",
	}, &out)
	// One build in a filtered answer is too thin to judge; the follow-up lane lookup has no canned
	// answer here, and the note must stand without it.
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "FEW BUILDS: only 1 build(s)") || !strings.Contains(notes, "machine_group=") {
		t.Errorf("notes = %q", notes)
	}
}

func TestSearchMetricValues_ExactMachineIsAnsweredWithItsGroup(t *testing.T) {
	t.Parallel()
	agent := linuxInstance(7)
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{valueRow("perfintDev", "idea", "2026-09-24 04:00:00", 1004, 1810, agent, "", "PerfTests_Linux", 1)}},
		// The lanes of the same window without the filter.
		fakeQueryResult{
			rows: [][]any{
				{"perfintDev", "idea", linuxGroup, "", uint32(118), uint32(118)},
				{"perfintDev", "idea", windowsGroup, "", uint32(40), uint32(40)},
			},
			verify: func(sql string, args []any) error {
				if strings.Contains(sql, "machine like ?") || slices.Contains(args, any(agent)) {
					return errors.New("the lane summary must ignore the machine filter")
				}
				if !strings.Contains(sql, "has(`measures.name`, ?)") || !strings.Contains(sql, "subtractDays(now(), ?)") {
					return fmt.Errorf("the lane summary must cover the same metric and window: %s", sql)
				}
				return nil
			},
		},
	)

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "machine": agent, "days": 45}, &out)
	if out.Count != 1 || out.Covered != "2026-09-24..2026-09-24 (1 of 45 requested days)" {
		t.Fatalf("count/covered = %d / %q", out.Count, out.Covered)
	}
	notes := joinNotes(out.Notes)
	for _, want := range []string{
		"FEW BUILDS: only 1 build(s) matched", "single-use cloud instances", fmt.Sprintf("machine_group=%q", linuxGroup),
		"(118 builds on 118 machines)", fmt.Sprintf("machine_group=%q mode=\"default\" (40 builds on 40 machines)", windowsGroup),
		"Do not judge a level or a step from this answer",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q: %s", want, notes)
		}
	}
}

func TestSearchMetricValues_EnoughBuildsCarryNoFewBuildsNotice(t *testing.T) {
	t.Parallel()
	rows := make([][]any, 0, thinBuilds)
	for i := range thinBuilds {
		rows = append(rows, valueRow("perfintDev", "idea", fmt.Sprintf("2026-09-24 0%d:00:00", i), uint32(1000+i), 1800, linuxInstance(i), "", "PerfTests_Linux", thinBuilds))
	}
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{rows: rows})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "machine_group": linuxGroup}, &out)
	if len(out.Notes) != 0 {
		t.Errorf("a complete answer must carry no notes, got %v", out.Notes)
	}
}

func TestSearchMetricValues_AbsoluteWindow(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{
			valueRow("perfintDev", "idea", "2026-09-12 21:00:00", 1002, 1810, linuxInstance(2), "", "T", 2),
			valueRow("perfintDev", "idea", "2026-09-10 09:00:00", 1001, 1800, linuxInstance(1), "", "T", 2),
		},
		verify: func(sql string, args []any) error {
			if !strings.Contains(sql, "and generated_time >= toDateTime(?) and generated_time < toDateTime(?)") || strings.Contains(sql, "now()") {
				return fmt.Errorf("expected an absolute window: %s", sql)
			}
			// `to` is a day, so the window ends when the next day starts.
			if !slices.Contains(args, "2026-09-10 00:00:00") || !slices.Contains(args, "2026-09-13 00:00:00") {
				return fmt.Errorf("window bounds missing: %v", args)
			}
			return nil
		},
	})

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "from": "2026-09-10", "to": "2026-09-12"}, &out)
	if out.Covered != "2026-09-10..2026-09-12 (full 3-day window)" {
		t.Errorf("covered = %q", out.Covered)
	}
}

func TestSearchMetricValues_ToAloneTakesTheDaysBeforeIt(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		verify: func(_ string, args []any) error {
			if !slices.Contains(args, "2026-09-03 00:00:00") || !slices.Contains(args, "2026-09-13 00:00:00") {
				return fmt.Errorf("expected the 10 days up to the end of 2026-09-12, got %v", args)
			}
			return nil
		},
	})
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "to": "2026-09-12", "days": 10}, nil)
}

func TestSearchMetricValues_RejectsContradictoryWindows(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea})
	cases := map[string]map[string]any{
		"from (2026-09-12) must be before to":  {"from": "2026-09-12", "to": "2026-09-10"},
		"either around_tc_build_id or from/to": {"from": "2026-09-12", "around_tc_build_id": 1300},
		"to must be a date":                    {"to": "yesterday"},
	}
	for want, extra := range cases {
		args := map[string]any{"project": stepProject, "metric_name": stepMetric}
		maps.Copy(args, extra)
		if msg := errorText(t, callTool(t, cs, "search_metric_values", args, nil)); !strings.Contains(msg, want) {
			t.Errorf("want %q, got %q", want, msg)
		}
	}
}

func TestSearchMetricValues_AroundBuild(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	locate := h.locateRow(t, 1300)
	locate[3] = "kt-master"
	stamp := historyStart.Add(30 * 6 * time.Hour).Format(stampLayout) // build 1300 is the 31st, one every six hours
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{locate}},
		fakeQueryResult{
			// Nearest to the build first, as the query orders them.
			rows: [][]any{
				valueRow("perfintDev", "idea", stamp, 1300, 2050, linuxInstance(30), "", "T", 40),
				valueRow("perfintDev", "idea", "2026-09-08 06:00:00", 1290, 1800, linuxInstance(29), "", "T", 40),
				valueRow("perfintDev", "idea", "2026-09-08 18:00:00", 1310, 2060, linuxInstance(31), "", "T", 40),
			},
			verify: func(sql string, args []any) error {
				for _, want := range []string{
					"generated_time >= subtractDays(toDateTime(?), ?) and generated_time <= addDays(toDateTime(?), ?)",
					"order by abs(toInt64(toUnixTimestamp(gen_time)) - toInt64(toUnixTimestamp(toDateTime(?))))",
				} {
					if !strings.Contains(sql, want) {
						return fmt.Errorf("sql misses %q: %s", want, sql)
					}
				}
				if !slices.Contains(args, "kt-master") || !slices.Contains(args, any(stamp)) || !slices.Contains(args, 7) {
					return fmt.Errorf("expected the branch and time of the build and days=7: %v", args)
				}
				return nil
			},
		},
	)

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "around_tc_build_id": 1300, "days": 7, "limit": 3}, &out)
	if out.Branch != "kt-master" {
		t.Errorf("branch = %q, want the branch of the build", out.Branch)
	}
	rows := out.Groups[0].Rows
	if len(rows) != 3 || rows[0].BuildID != 1310 || rows[1].BuildID != 1300 || rows[2].BuildID != 1290 {
		t.Errorf("rows must be newest first whatever the query order: %+v", rows)
	}
	notes := joinNotes(out.Notes)
	for _, want := range []string{"TRUNCATED at limit=3 rows, nearest to the build first", "3 of 40 matching rows", "builds further from it exist"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q: %s", want, notes)
		}
	}
}

func TestSearchMetricValues_SizeBudgetCutIsNoted(t *testing.T) {
	t.Parallel()
	const total = 400
	rows := make([][]any, 0, total)
	start := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)
	for i := range total {
		stamp := start.Add(-time.Duration(i) * time.Hour).Format(stampLayout)
		rows = append(rows, valueRow("perfintDev", "idea", stamp, uint32(5000-i), 1800, linuxInstance(i), "", "ijplatform_master_PerformanceTests_Linux", total))
	}
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{rows: rows})

	var out searchMetricValuesOutput
	res := callTool(t, cs, "search_metric_values", map[string]any{"project": stepProject, "metric_name": stepMetric, "days": 30, "limit": 1000}, &out)
	if res.IsError {
		t.Fatal(errorText(t, res))
	}
	if out.Count >= total || out.Count < 50 {
		t.Fatalf("count = %d: the answer must be cut by size, not emptied", out.Count)
	}
	// The budget is what the rows really take in the answer, not an estimate of it.
	if encoded, err := json.Marshal(out.Groups[0].Rows); err != nil || len(encoded) > rowsByteBudget || len(encoded) < rowsByteBudget*9/10 {
		t.Errorf("the rows take %d bytes, want just under the budget of %d (%v)", len(encoded), rowsByteBudget, err)
	}
	notes := joinNotes(out.Notes)
	for _, want := range []string{fmt.Sprintf("TRUNCATED at %d rows, the size budget of one answer", out.Count), fmt.Sprintf("%d of %d matching rows", out.Count, total), "from/to", `aggregate="daily"`} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q: %s", want, notes)
		}
	}
	if size := len(fmt.Sprintf("%+v", res.StructuredContent)); size > 25000 {
		t.Errorf("answer is about %d bytes, over the output limit", size)
	}
}

func TestSearchMetricValues_EmptyResultSuggestsSimilarMetric(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{},
		fakeQueryResult{rows: [][]any{{"completion#firstElementShown#mean_value"}, {"completion#mean_value"}, {"JVM.gcTime"}}},
	)

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": "kotlin/completion", "metric_name": "completion#firstElementShown"}, &out)
	notes := joinNotes(out.Notes)
	if !strings.Contains(notes, "its metrics with a similar name") || !strings.Contains(notes, `"completion#firstElementShown#mean_value"`) {
		t.Errorf("notes = %q", notes)
	}
	if strings.Contains(notes, "JVM.gcTime") {
		t.Errorf("an unrelated metric must not be suggested: %s", notes)
	}
}

func TestSearchMetricValues_EmptyResultSuggestsSimilarProject(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{},
		fakeQueryResult{}, // the project records no metric at all: it does not exist
		fakeQueryResult{
			rows: [][]any{{"intellij_commit/findUsages/Library_getName"}, {"intellij_commit/findUsages/String_toString"}},
			verify: func(sql string, args []any) error {
				if !strings.Contains(sql, "positionCaseInsensitive(project, ?) > 0") || !slices.Contains(args, "intellij") {
					return fmt.Errorf("candidates must be narrowed by the words of the guess: %s %v", sql, args)
				}
				return nil
			},
		},
	)

	var out searchMetricValuesOutput
	callToolOK(t, cs, "search_metric_values", map[string]any{"project": "intellij_commit/findUsage/Library_getName", "metric_name": stepMetric}, &out)
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "projects with a similar name") || !strings.Contains(notes, `"intellij_commit/findUsages/Library_getName"`) {
		t.Errorf("notes = %q", notes)
	}
}

// --- name discovery ------------------------------------------------------------------

func TestRankSimilar(t *testing.T) {
	t.Parallel()
	candidates := []string{
		"completion#firstElementShown#mean_value", "completion#mean_value", "completion", "firstCodeAnalysis#mean_value",
		"JVM.totalCpuTimeMs", "localInspections", "fus_reopen_startup_first_ui_shown",
	}
	got := rankSimilar("completion#firstElementShown", candidates, 3)
	if len(got) == 0 || got[0] != "completion#firstElementShown#mean_value" {
		t.Errorf("best match = %v", got)
	}
	if slices.Contains(got, "JVM.totalCpuTimeMs") || slices.Contains(got, "localInspections") {
		t.Errorf("unrelated names suggested: %v", got)
	}
	// A typo of one character still finds the name.
	if typo := rankSimilar("localInspection", candidates, 3); len(typo) == 0 || typo[0] != "localInspections" {
		t.Errorf("typo match = %v", typo)
	}
	if none := rankSimilar("zzz", candidates, 3); len(none) != 0 {
		t.Errorf("nothing resembles zzz, got %v", none)
	}
}

func TestNameTokens(t *testing.T) {
	t.Parallel()
	got := nameTokens("completion#firstElementShown#mean_value")
	want := []string{"completion", "first", "element", "shown", "mean", "value"}
	if !slices.Equal(got, want) {
		t.Errorf("tokens = %v, want %v", got, want)
	}
}

func TestSearchMetricNames_NameContains(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{{"perfintDev", "idea", "completion#firstElementShown#mean_value"}},
		verify: func(sql string, args []any) error {
			if !strings.Contains(sql, "positionCaseInsensitive(metric_name, ?) > 0") || !slices.Contains(args, "firstelement") {
				return fmt.Errorf("expected a case-insensitive substring filter: %s", sql)
			}
			return nil
		},
	})

	var out searchMetricNamesOutput
	callToolOK(t, cs, "search_metric_names", map[string]any{"project": "kotlin/completion", "name_contains": "firstelement"}, &out)
	if out.Count != 1 || out.Rows[0].Name != "completion#firstElementShown#mean_value" {
		t.Errorf("out = %+v", out)
	}
}

func TestSearchMetricNames_EmptyResultSuggestsSimilarNames(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{},
		fakeQueryResult{rows: [][]any{{"localInspections"}, {"localInspections#mean_value"}, {"JVM.gcTime"}}},
	)

	var out searchMetricNamesOutput
	callToolOK(t, cs, "search_metric_names", map[string]any{"project": "kotlin/localInspection", "name_pattern": "firstCodeAnalysis"}, &out)
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "no metric name matched") || strings.Contains(notes, "similar name") {
		t.Errorf("nothing resembles the pattern, so nothing may be suggested: %q", notes)
	}

	cs = newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{},
		fakeQueryResult{rows: [][]any{{"localInspections"}, {"localInspections#mean_value"}, {"JVM.gcTime"}}},
	)
	callToolOK(t, cs, "search_metric_names", map[string]any{"project": "kotlin/localInspection", "name_pattern": "localInspection%mean"}, &out)
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "metrics of this project with a similar name") || !strings.Contains(notes, `"localInspections#mean_value"`) {
		t.Errorf("notes = %q", notes)
	}
}

func TestSearchMetricNames_LongListIsCutBySize(t *testing.T) {
	t.Parallel()
	rows := make([][]any, 0, 500)
	for i := range 500 {
		rows = append(rows, []any{"perfintDev", "idea", fmt.Sprintf("workspaceModel.workspaceFileIndexData.metric.number.%03d.ms", i)})
	}
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{rows: rows})

	var out searchMetricNamesOutput
	callToolOK(t, cs, "search_metric_names", map[string]any{"project": "p"}, &out)
	if out.Count >= 500 || out.Count < 100 {
		t.Fatalf("count = %d", out.Count)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "TRUNCATED") || !strings.Contains(notes, "name_contains") {
		t.Errorf("notes = %q", notes)
	}
}

func TestListProjects_ProjectContains(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea}, fakeQueryResult{
		rows: [][]any{{"perfintDev", "idea", stepProject}},
		verify: func(sql string, args []any) error {
			if !strings.Contains(sql, "and positionCaseInsensitive(project, ?) > 0") || !slices.Contains(args, "findusages") {
				return fmt.Errorf("expected a case-insensitive substring filter: %s", sql)
			}
			return nil
		},
	})

	var out listProjectsOutput
	callToolOK(t, cs, "list_projects", map[string]any{"project_contains": "findusages"}, &out)
	if out.Count != 1 || out.Rows[0].Project != stepProject {
		t.Errorf("out = %+v", out)
	}
}

func TestListProjects_EmptyResultSuggestsSimilarProjects(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{},
		fakeQueryResult{rows: [][]any{{stepProject}, {"spring_boot/completion"}}},
	)

	var out listProjectsOutput
	callToolOK(t, cs, "list_projects", map[string]any{"project_pattern": "intellij_commit/findUsage/Library_getNam"}, &out)
	notes := joinNotes(out.Notes)
	if !strings.Contains(notes, "projects with a similar name") || !strings.Contains(notes, stepProject) || strings.Contains(notes, "spring_boot") {
		t.Errorf("notes = %q", notes)
	}
}

// --- list_builds ---------------------------------------------------------------------

func TestListBuilds_AroundABuildShowsItsLane(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{devIde, devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{
			rows: h.series,
			verify: func(sql string, args []any) error {
				// Without a lane filter the table shows the lane of the build.
				if !strings.Contains(sql, "and (machine like 'intellij-linux-performance-aws-i-%'") || !strings.Contains(sql, "and mode = ?") {
					return fmt.Errorf("expected the lane of the build as the filter: %s", sql)
				}
				if strings.Contains(sql, "perfintDev.ide ") || !slices.Contains(args, "master") {
					return errors.New("expected the table and branch of the build")
				}
				return nil
			},
		},
		fakeQueryResult{rows: [][]any{
			commitsRow(1280, "head-128", "tail-128"), commitsRow(1290, "head-129", "tail-129"), commitsRow(1300, "head-130", "tail-130"),
			commitsRow(1310, "head-130", "tail-130"), commitsRow(1320, "head-132", "tail-132"),
		}},
	)

	var out listBuildsOutput
	callToolOK(t, cs, "list_builds", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300, "before": 2, "after": 2}, &out)
	if len(out.Lanes) != 1 || out.Count != 5 || !strings.Contains(out.Centre, "build 1300") {
		t.Fatalf("out = %+v", out)
	}
	lane := out.Lanes[0]
	if lane.MachineGroup != linuxGroup || lane.Mode != "default" || lane.BuildType != "PerfTests_Linux" || lane.OS != "Linux" {
		t.Errorf("lane header = %+v", lane)
	}
	if lane.OlderNotShown != 28 || lane.NewerNotShown != 27 {
		t.Errorf("builds not shown: %d older, %d newer", lane.OlderNotShown, lane.NewerNotShown)
	}
	ids := make([]uint32, 0, len(lane.Builds))
	for _, b := range lane.Builds {
		ids = append(ids, b.BuildID)
	}
	if !slices.Equal(ids, []uint32{1280, 1290, 1300, 1310, 1320}) {
		t.Errorf("builds = %v, want oldest first around the centre", ids)
	}
	centre, twin := lane.Builds[2], lane.Builds[3]
	if centre.Mark != "centre build" || centre.LastCommit != "head-130" || centre.FirstCommit != "tail-130" || centre.Commits != 2 || centre.Value == nil {
		t.Errorf("centre row = %+v", centre)
	}
	if twin.Mark != "same revision as the centre build" || centre.Machine == twin.Machine {
		t.Errorf("twin row = %+v", twin)
	}
	if centre.BuildType != "" {
		t.Errorf("a lane of one configuration names it once, not per row: %+v", centre)
	}
}

func TestListBuilds_SameRevisionOnly(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	h.add(laneSpec{machine: windowsInstance, buildType: "PerfTests_Windows", firstID: 9001, start: historyStart.Add(181 * time.Hour), every: time.Hour, values: []float64{3000, 3010}})
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{
			rows: h.series,
			verify: func(sql string, args []any) error {
				if strings.Contains(sql, "machine like") || strings.Contains(sql, "mode = ?") {
					return errors.New("twins are looked for in every lane")
				}
				// Every build of the window costs a commit lookup, and twins run within days.
				centre := h.locateRow(t, 1300)[7]
				if i := slices.Index(args, centre); i < 0 || !slices.Equal(args[i:i+4], []any{centre, revisionDays, centre, revisionDays}) {
					return fmt.Errorf("twins are looked for within %d days of the build: %v", revisionDays, args)
				}
				return nil
			},
		},
		fakeQueryResult{rows: [][]any{
			commitsRow(1300, "rev-A", "rev-A-tail"), commitsRow(1310, "rev-A", "rev-A-tail"), commitsRow(9001, "rev-A", "rev-A-tail"),
			commitsRow(9011, "rev-B", "rev-B-tail"), commitsRow(1290, "rev-0", "rev-0-tail"),
		}},
	)

	var out listBuildsOutput
	callToolOK(t, cs, "list_builds", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300, "same_revision_only": true}, &out)
	if out.Count != 3 || len(out.Lanes) != 2 || !strings.Contains(out.Centre, "revision rev-A") {
		t.Fatalf("out = %+v", out)
	}
	if lane := out.Lanes[0]; lane.MachineGroup != linuxGroup || len(lane.Builds) != 2 || lane.Builds[0].Mark != "centre build" || lane.Builds[1].BuildID != 1310 {
		t.Errorf("lane of the build = %+v", lane)
	}
	if lane := out.Lanes[1]; lane.MachineGroup != windowsGroup || len(lane.Builds) != 1 || lane.Builds[0].BuildID != 9001 {
		t.Errorf("other lane = %+v", lane)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "3 build(s) of this project end at commit rev-A within 3 day(s) of build 1300, 1 of them in its lane") {
		t.Errorf("notes = %q", notes)
	}
}

func TestListBuilds_ByDateShowsEveryLaneWithinTheBudget(t *testing.T) {
	t.Parallel()
	h := &history{}
	for lane := range 8 {
		h.add(laneSpec{
			machine:   func(i int) string { return fmt.Sprintf("pool-%d-agent-aws-i-0%016x", lane, i) },
			buildType: "T", firstID: uint32(1000 + lane), start: historyStart.Add(time.Duration(lane) * time.Minute), every: 6 * time.Hour,
			values: noisy(uint32(lane), 40, 1000, 10),
		})
	}
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{
			rows: h.series,
			verify: func(_ string, args []any) error {
				if !slices.Contains(args, "2026-09-06 00:00:00") || !slices.Contains(args, defaultBranch) {
					return fmt.Errorf("expected the date as the centre and the default branch: %v", args)
				}
				return nil
			},
		},
		fakeQueryResult{},
	)

	var out listBuildsOutput
	callToolOK(t, cs, "list_builds", map[string]any{"project": stepProject, "metric_name": stepMetric, "date": "2026-09-06"}, &out)
	if len(out.Lanes) != 8 || out.Count > maxListedBuilds {
		t.Fatalf("lanes = %d, builds = %d (max %d)", len(out.Lanes), out.Count, maxListedBuilds)
	}
	notes := joinNotes(out.Notes)
	if !strings.Contains(notes, "8 lanes match, so each shows at most 3 builds before and 3 after") || !strings.Contains(notes, "no commits are stored") {
		t.Errorf("notes = %q", notes)
	}
	if lane := out.Lanes[0]; len(lane.Builds) != 7 || lane.OlderNotShown == 0 || lane.NewerNotShown == 0 {
		t.Errorf("lane = %d builds, %d older and %d newer not shown", len(lane.Builds), lane.OlderNotShown, lane.NewerNotShown)
	}
}

// Without a build nothing says which table holds the project: a lookup that reads no measures finds
// it, and the series is read from that table alone.
func TestListBuilds_ByDateReadsOnlyTheTablesOfTheProject(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{devIde, devIdea},
		fakeQueryResult{
			rows: [][]any{{"perfintDev", "idea"}},
			verify: func(sql string, args []any) error {
				if strings.Contains(sql, "array join") || strings.Contains(sql, "measures") || strings.Count(sql, " limit 1") != 2 {
					return fmt.Errorf("the table lookup must read no measures and one row per table: %s", sql)
				}
				if !slices.Contains(args, stepProject) || !slices.Contains(args, defaultBranch) || !slices.Contains(args, "2026-09-08 00:00:00") {
					return fmt.Errorf("the table lookup takes the project, the branch and the window: %v", args)
				}
				return nil
			},
		},
		fakeQueryResult{
			rows: h.series,
			verify: func(sql string, _ []any) error {
				if strings.Contains(sql, "perfintDev.ide ") || !strings.Contains(sql, "perfintDev.idea ") {
					return fmt.Errorf("the series must be read from the table of the project only: %s", sql)
				}
				return nil
			},
		},
		fakeQueryResult{},
	)

	var out listBuildsOutput
	callToolOK(t, cs, "list_builds", map[string]any{"project": stepProject, "metric_name": stepMetric, "date": "2026-09-08"}, &out)
	if len(out.Lanes) != 1 || out.Lanes[0].Table != "idea" {
		t.Fatalf("lanes = %+v", out.Lanes)
	}
}

func TestListBuilds_ByDateOfAnUnknownProjectSuggestsProjects(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{devIde, devIdea},
		fakeQueryResult{}, // no table holds the project
		fakeQueryResult{rows: [][]any{{stepProject}, {"spring_boot/completion"}}},
	)
	msg := errorText(t, callTool(t, cs, "list_builds", map[string]any{"project": "intellij_commit/findUsage/Library_getNam", "metric_name": stepMetric, "date": "2026-09-08"}, nil))
	for _, want := range []string{"has no run on branch=\"master\"", "similar name", stepProject} {
		if !strings.Contains(msg, want) {
			t.Errorf("error misses %q: %s", want, msg)
		}
	}
}

func TestListBuilds_RequiresACentre(t *testing.T) {
	t.Parallel()
	cs := newTestClient(t, []tableRef{anyTable})
	cases := map[string]map[string]any{
		"pass tc_build_id or date":             {"project": "p", "metric_name": "m"},
		"same_revision_only needs tc_build_id": {"project": "p", "metric_name": "m", "date": "2026-09-01", "same_revision_only": true},
		"metric_name is required":              {"project": "p", "metric_name": "", "tc_build_id": 1},
		"date must be a date":                  {"project": "p", "metric_name": "m", "date": "soon"},
	}
	for want, args := range cases {
		if msg := errorText(t, callTool(t, cs, "list_builds", args, nil)); !strings.Contains(msg, want) {
			t.Errorf("want %q, got %q", want, msg)
		}
	}
}

// --- compare_siblings ----------------------------------------------------------------

// siblingQueryRow is a row of the sibling query: project_name, values_before, values_after, in_current,
// value_current, in_previous, value_previous. inPair says that the project ran in both builds of the
// reported pair: its values there are the last one before and the first one after.
func siblingQueryRow(project string, before, after []float64, inPair bool) []any {
	if !inPair {
		return []any{project, before, after, uint8(0), 0.0, uint8(0), 0.0}
	}
	return []any{project, before, after, uint8(1), after[0], uint8(1), before[len(before)-1]}
}

// level is 30 builds scattered ±20 around a level.
func level(seed uint32, around float64) []float64 {
	return noisy(seed, 30, around, 20)
}

func TestCompareSiblings_SiblingsOfTheSameBuild(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{devIde, devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{
			rows: [][]any{
				siblingQueryRow("intellij_commit/findUsages/Application_runReadAction", level(1, 2400), level(2, 2405), true),
				siblingQueryRow(stepProject, level(3, 1800), level(4, 2050), true),
				siblingQueryRow("intellij_commit/findUsages/String_toString", level(5, 2100), level(6, 2350), true),
				siblingQueryRow("intellij_commit/findUsages/Rare", []float64{500, 505}, []float64{900}, false),
				siblingQueryRow("intellij_commit/findUsages/New", nil, []float64{700, 705, 695, 700}, false),
				// A count that was 0 in every build before and 4 in every build after.
				siblingQueryRow("intellij_commit/findUsages/FromZero", slices.Repeat([]float64{0}, 30), slices.Repeat([]float64{4}, 30), false),
				// Half of the noise amplitude: visible in the ranks, not separated.
				siblingQueryRow("intellij_commit/findUsages/Slightly", noisy(3, 30, 1800, 60), noisy(4, 30, 1825, 60), false),
			},
			verify: func(sql string, args []any) error {
				for _, want := range []string{
					"project in (select distinct project from perfintDev.idea where tc_build_id = 1300",
					// A sibling is split at its own run in the reported build, else at the time of the
					// reported run: by generated_time, as check_step does, and not by build id.
					"if(countIf(build_id = 1300) > 0, minIf(gen_time, build_id = 1300), toDateTime(?)) as split_time",
					"arrayFilter(p -> p.1 < split_time, points), -30)", "arrayFilter(p -> p.1 >= split_time, points), 1, 30)",
					"maxIf(value, build_id = 1290)", "and (machine like 'intellij-linux-performance-aws-i-%'", "and mode = ?",
					"where has(`measures.name`, ?) and m_name = ? and branch = ?", "group by project_name, build_id", "group by project_name)",
				} {
					if !strings.Contains(sql, want) {
						return fmt.Errorf("sql misses %q: %s", want, sql)
					}
				}
				if strings.Contains(sql, "build_id < 1300") || strings.Contains(sql, "build_id >= 1300") {
					return fmt.Errorf("the sides must not be split by build id: %s", sql)
				}
				if got, want := strings.Count(sql, "?"), len(args); got != want {
					return fmt.Errorf("%d placeholders, %d args", got, want)
				}
				if args[0] != h.locateRow(t, 1300)[7] {
					return fmt.Errorf("the first argument is the time of the reported run: %v", args)
				}
				return nil
			},
		},
	)

	var out compareSiblingsOutput
	callToolOK(t, cs, "compare_siblings", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300, "prev_tc_build_id": 1290}, &out)
	if out.MachineGroup != linuxGroup || out.Mode != "default" || out.Count != 6 || !strings.Contains(out.Family, "TeamCity build 1300") {
		t.Fatalf("out = %+v", out)
	}
	r := out.Reported
	if r == nil || r.Moved != movedUp || r.BuildsBefore != 30 || r.BuildsAfter != 30 || r.PairsHigher != 100 || r.PairDeltaPct == nil {
		t.Fatalf("reported = %+v", out.Reported)
	}
	if r.ShiftPct < 13 || r.ShiftPct > 15 || r.NoisePct <= 0 || r.NoisePct > 2 {
		t.Errorf("reported: shift %v%%, noise %v%%", r.ShiftPct, r.NoisePct)
	}
	// The siblings that moved come first, then the possible ones, the flat ones, and those without enough builds.
	moved := make([]string, 0, len(out.Siblings))
	for _, s := range out.Siblings {
		moved = append(moved, s.Moved)
	}
	if !slices.Equal(moved, []string{movedUp, movedUp, movedPossiblyUp, movedFlat, movedTooFew, movedTooFew}) {
		t.Errorf("order = %v", moved)
	}
	if up := out.Siblings[0]; up.Project != "intellij_commit/findUsages/String_toString" || up.ShiftPct < 11 || up.ShiftPct > 13 || up.ValuePrev == nil || up.ValueCurrent == nil {
		t.Errorf("sibling that moved = %+v", up)
	}
	// A move away from 0 has no percentage, but it is a move.
	if zero := out.Siblings[1]; zero.Project != "intellij_commit/findUsages/FromZero" || zero.ShiftPct != 0 || zero.NoisePct != 0 || zero.MedianAfter != 4 {
		t.Errorf("sibling that moved from 0 = %+v", zero)
	}
	if rare := out.Siblings[4]; rare.ValueCurrent != nil || rare.PairDeltaPct != nil {
		t.Errorf("a sibling that did not run in the pair must carry no pair values: %+v", rare)
	}
	for _, want := range []string{"Of 6 sibling(s): 2 moved up, 0 moved down, 1 possibly moved, 1 flat, 2 with too few builds", "2 of 4 siblings moved up with it (1 more possibly)"} {
		if !strings.Contains(out.Answer, want) {
			t.Errorf("answer misses %q: %s", want, out.Answer)
		}
	}
}

func TestCompareSiblings_FallsBackToTheFamilyByName(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		// The build ran this project alone...
		fakeQueryResult{rows: [][]any{siblingQueryRow(stepProject, level(3, 1800), level(4, 2050), true)}},
		// ...so the tests next to it by name are the family.
		fakeQueryResult{
			rows: [][]any{
				siblingQueryRow(stepProject, level(3, 1800), level(4, 2050), true),
				siblingQueryRow("intellij_commit/findUsages/String_toString", level(5, 2100), level(6, 2104), false),
				siblingQueryRow("intellij_commit/findUsages/Application_runReadAction", level(1, 2400), level(2, 2395), false),
			},
			verify: func(sql string, args []any) error {
				if !strings.Contains(sql, "and project like ?") || !slices.Contains(args, `intellij\_commit/findUsages/%`) {
					return fmt.Errorf("expected the folder of the project as a LIKE pattern: %v", args)
				}
				return nil
			},
		},
	)

	var out compareSiblingsOutput
	callToolOK(t, cs, "compare_siblings", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300}, &out)
	if out.Count != 2 || !strings.Contains(out.Family, "intellij_commit/findUsages/...") {
		t.Fatalf("out = %+v", out)
	}
	// Flat siblings speak for a cause of the reported test; they do not prove it.
	if !strings.Contains(out.Answer, "No sibling moved up with it, not even weakly") || !strings.Contains(out.Answer, "specific to the reported test") ||
		strings.Contains(out.Answer, "ruled out") {
		t.Errorf("answer = %s", out.Answer)
	}
}

// A sibling with a possible shift is neither a control that moved nor one that stayed.
func TestCompareSiblings_PossibleShiftsAreNotFlat(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{rows: [][]any{
			siblingQueryRow(stepProject, level(3, 1800), level(4, 2050), true),
			siblingQueryRow("intellij_commit/findUsages/Slightly", noisy(3, 30, 1800, 60), noisy(4, 30, 1825, 60), true),
			siblingQueryRow("intellij_commit/findUsages/String_toString", level(5, 2100), level(6, 2104), true),
		}},
	)

	var out compareSiblingsOutput
	callToolOK(t, cs, "compare_siblings", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300}, &out)
	if slightly := out.Siblings[0]; slightly.Moved != movedPossiblyUp || slightly.ShiftPct <= 0 || slightly.ShiftPct > 2.5 {
		t.Fatalf("a shift of 1.4%% that the ranks see must not be flat: %+v", slightly)
	}
	if !strings.Contains(out.Answer, "No sibling moved up clearly, but 1 of 2 show a possible shift that way") || strings.Contains(out.Answer, "is specific to") {
		t.Errorf("answer = %s", out.Answer)
	}
}

func TestCompareSiblings_LimitCutIsNoted(t *testing.T) {
	t.Parallel()
	h := stepHistory()
	rows := make([][]any, 0, 13)
	rows = append(rows, siblingQueryRow(stepProject, level(3, 1800), level(4, 2050), true))
	for i := range 12 {
		// Sibling00 and Sibling01 stay at their level; the others move up, further with every index.
		rows = append(rows, siblingQueryRow(fmt.Sprintf("intellij_commit/findUsages/Sibling%02d", i), level(uint32(50+i), 2000), level(uint32(70+i), 2000+float64(max(i-1, 0))*40), true))
	}
	cs := newTestClient(t, []tableRef{devIdea},
		fakeQueryResult{rows: [][]any{h.locateRow(t, 1300)}},
		fakeQueryResult{rows: rows},
	)

	var out compareSiblingsOutput
	callToolOK(t, cs, "compare_siblings", map[string]any{"project": stepProject, "metric_name": stepMetric, "tc_build_id": 1300, "limit": 5}, &out)
	if out.Count != 12 || len(out.Siblings) != 5 {
		t.Fatalf("count = %d, listed = %d", out.Count, len(out.Siblings))
	}
	if out.Siblings[0].Project != "intellij_commit/findUsages/Sibling11" {
		t.Errorf("the sibling that moved most must come first, got %s", out.Siblings[0].Project)
	}
	if notes := joinNotes(out.Notes); !strings.Contains(notes, "TRUNCATED: 5 of 12 siblings are listed") {
		t.Errorf("notes = %q", notes)
	}
	// The counts of the answer cover every sibling, not only the listed ones: 10 moved up, 2 are flat.
	if !strings.Contains(out.Answer, "Of 12 sibling(s): 10 moved up, 0 moved down, 0 possibly moved, 2 flat") || !strings.Contains(out.Answer, "Most siblings (10 of 12) moved up with it") {
		t.Errorf("answer = %s", out.Answer)
	}
}
