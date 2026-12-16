package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const recoveryBody = `{"series":{"instance":"ijperf-pilot","db":"perfint","table":"idea","project":"petclinic","metric":"openProject",` +
	`"branch":"master","machine":"linux-01","mode":"default","buildType":"Idea_Open","unit":"ms","better":"LOWER","statistic":"median"},` +
	`"afterTime":"2026-12-07T10:00:00Z","limit":2%s}`

var recoveryTables = []tableRef{
	{Database: "perfint", Table: "idea", HasInstallerID: true, HasBuildComponents: true, HasMode: true, HasBuildType: true},
	{Database: "perfint", Table: "goland", HasMode: true, HasBuildType: true},
}

func postMeasurements(t *testing.T, db *fakeDriver, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler := newTestService(db, recoveryTables).measurementsHandler(MeasurementsConfig{Tokens: []string{"reader"}, CI: "tc-pilot"})
	request := httptest.NewRequest(http.MethodPost, MeasurementsPath, strings.NewReader(body))
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestMeasurementsRequireTheRecoveryToken(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"", "other"} {
		if got := postMeasurements(t, &fakeDriver{}, token, fmt.Sprintf(recoveryBody, "")); got.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: status %d, want 401", token, got.Code)
		}
	}
	// No configured token closes the endpoint.
	handler := newTestService(&fakeDriver{}, recoveryTables).measurementsHandler(MeasurementsConfig{Tokens: []string{""}})
	request := httptest.NewRequest(http.MethodPost, MeasurementsPath, strings.NewReader(fmt.Sprintf(recoveryBody, "")))
	request.Header.Set("Authorization", "Bearer ")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("empty token: status %d, want 401", recorder.Code)
	}
}

func TestMeasurementsReadOneLaneOldestFirstAndPage(t *testing.T) {
	t.Parallel()
	db := &fakeDriver{}
	db.push(fakeQueryResult{
		verify: func(sql string, args []any) error {
			for _, want := range []string{
				"from perfint.idea", "generated_time > toDateTime(?)", "branch = ?", "mode = ?", "tc_build_type like ?",
				"limit 1 by build_id limit ?",
			} {
				if !strings.Contains(sql, want) {
					return fmt.Errorf("sql lacks %q: %s", want, sql)
				}
			}
			if args[len(args)-1] != 3 {
				return fmt.Errorf("limit arg %v, want limit+1", args[len(args)-1])
			}
			return nil
		},
		rows: [][]any{
			{int64(1765188000), uint32(12808), 12050.0, uint16(253), uint16(100), uint16(0), uint32(46008)},
			{int64(1765274400), uint32(12809), 11990.0, uint16(253), uint16(101), uint16(0), uint32(0)},
			{int64(1765360800), uint32(12810), 12010.0, uint16(253), uint16(102), uint16(0), uint32(0)},
		},
	})
	recorder := postMeasurements(t, db, "reader", fmt.Sprintf(recoveryBody, ""))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d: %s", recorder.Code, recorder.Body)
	}
	var answer recoveryMeasurements
	if err := json.Unmarshal(recorder.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Items) != 2 || answer.NextCursor == "" || answer.AsOf == "" {
		t.Fatalf("want two items and a cursor, got %+v", answer)
	}
	first := answer.Items[0].Run
	if first.CI != "tc-pilot" || first.BuildID != "12808" || first.RunKey != "12808" || first.InstallerBuildID != "46008" ||
		first.ObservedAt != "2025-12-08T10:00:00Z" || first.BuildNumber != "253.100" || !strings.Contains(first.URL, "12808") {
		t.Fatalf("unexpected first run %+v", first)
	}
	if answer.Items[1].Run.InstallerBuildID != "" {
		t.Fatalf("a run without an installer has no installerBuildId: %+v", answer.Items[1].Run)
	}

	// The next page continues after the last run returned.
	next := &fakeDriver{}
	next.push(fakeQueryResult{verify: func(sql string, args []any) error {
		if !strings.Contains(sql, "(toInt64(toUnixTimestamp(generated_time)), tc_build_id) > (?, ?)") {
			return fmt.Errorf("no keyset condition: %s", sql)
		}
		if args[4] != int64(1765274400) || args[5] != int64(1765274400) || args[6] != uint32(12809) {
			return fmt.Errorf("unexpected keyset args %v", args)
		}
		return nil
	}})
	page := postMeasurements(t, next, "reader", fmt.Sprintf(recoveryBody, fmt.Sprintf(`,"cursor":%q`, answer.NextCursor)))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `"items":[]`) {
		t.Fatalf("next page: %d %s", page.Code, page.Body)
	}
}

func TestMeasurementsRejectInvalidQueries(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"unknown field":   `{"series":{},"afterTime":"x","limit":1,"extra":1}`,
		"missing series":  `{"afterTime":"2026-12-07T10:00:00Z","limit":1}`,
		"limit too large": strings.Replace(fmt.Sprintf(recoveryBody, ""), `"limit":2`, `"limit":101`, 1),
		"bad time":        strings.Replace(fmt.Sprintf(recoveryBody, ""), "2026-12-07T10:00:00Z", "yesterday", 1),
		"bad cursor":      fmt.Sprintf(recoveryBody, `,"cursor":"!!"`),
		"unknown table":   strings.Replace(fmt.Sprintf(recoveryBody, ""), `"table":"idea"`, `"table":"nope"`, 1),
		"blank metric":    strings.Replace(fmt.Sprintf(recoveryBody, ""), `"metric":"openProject"`, `"metric":""`, 1),
	}
	for name, body := range cases {
		recorder := postMeasurements(t, &fakeDriver{}, "reader", body)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `"code":"invalid"`) {
			t.Errorf("%s: %d %s", name, recorder.Code, recorder.Body)
		}
	}
}

func TestMeasurementsAnswer503WhenClickHouseFails(t *testing.T) {
	t.Parallel()
	db := &fakeDriver{}
	db.push(fakeQueryResult{queryErr: errors.New("connection refused")})
	recorder := postMeasurements(t, db, "reader", fmt.Sprintf(recoveryBody, ""))
	if recorder.Code != http.StatusServiceUnavailable || strings.Contains(recorder.Body.String(), "refused") {
		t.Fatalf("status %d body %s", recorder.Code, recorder.Body)
	}
}
