package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
)

func TestPointRunsReadTheBuildsOfTheSeriesOnTheMachine(t *testing.T) {
	t.Parallel()
	db := &fakeDriver{}
	db.push(fakeQueryResult{
		verify: func(sql string, args []any) error {
			for _, want := range []string{"from perfint.idea", "machine = ?", "tc_build_id in (?,?)", "mode = ?", "limit 1 by build_id"} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("sql lacks %q: %s", want, sql)
				}
			}
			want := []any{"petclinic", "openProject", "openProject", "master", "linux-01", uint32(13), uint32(12), ""}
			if fmt.Sprint(args) != fmt.Sprint(want) {
				return fmt.Errorf("args %v, want %v", args, want)
			}
			return nil
		},
		rows: [][]any{
			{int64(1765086400), uint32(12), 100.0, "Idea_Open", uint16(253), uint16(100), uint16(0)},
			{int64(1765172800), uint32(13), 130.0, "Idea_Open", uint16(253), uint16(101), uint16(0)},
		},
	})
	runs, err := newTestService(db, recoveryTables).pointRuns(context.Background(), incidents.PointQuery{
		DB: "perfint", Table: "idea", Project: "petclinic", Metric: "openProject", Branch: "master", Machine: "linux-01",
		Mode: "default", BuildIDs: []uint64{13, 12},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := runs[13]
	if got.Value != 130 || got.BuildType != "Idea_Open" || got.BuildNumber != "253.101" || !got.ObservedAt.Equal(time.Unix(1765172800, 0)) {
		t.Fatalf("run 13: %+v", got)
	}
	if runs[12].Value != 100 {
		t.Fatalf("run 12: %+v", runs[12])
	}
}

func TestPointRunsRefuseAnUnknownTable(t *testing.T) {
	t.Parallel()
	_, err := newTestService(&fakeDriver{}, recoveryTables).pointRuns(context.Background(), incidents.PointQuery{
		DB: "perfint", Table: "nope", BuildIDs: []uint64{1},
	})
	if err == nil {
		t.Fatal("want an error for an unknown table")
	}
}

func TestChartLanesListTheDistinctLanesOfTheProjects(t *testing.T) {
	t.Parallel()
	db := &fakeDriver{}
	db.push(fakeQueryResult{
		verify: func(sql string, args []any) error {
			for _, want := range []string{"select distinct", "from perfint.idea", "project in (?,?)", "toString(mode)", "generated_time > toDateTime(?)"} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("sql lacks %q: %s", want, sql)
				}
			}
			return nil
		},
		rows: [][]any{{"petclinic", "master", "linux-01", "", "Idea_Open"}},
	})
	lanes, err := newTestService(db, recoveryTables).chartLanes(context.Background(), "perfint", "idea", []string{"petclinic", "kotlin"}, time.Unix(1765000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 1 || lanes[0].Machine != "linux-01" || lanes[0].BuildType != "Idea_Open" {
		t.Fatalf("lanes %+v", lanes)
	}
}
