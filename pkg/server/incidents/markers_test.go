package incidents

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const markersBody = `{"db":"perfintDev","table":"idea","projects":["petclinic"],"metrics":["openProject"],"days":30}`

func TestChartSeriesNameTheLanesAsObservationsDo(t *testing.T) {
	t.Parallel()
	lanes := []contract.ChartLane{
		{Project: "petclinic", Branch: "master", Machine: "intellij-linux-performance-aws-i-01", Mode: "", BuildType: "bt"},
		{Project: "petclinic", Branch: "master", Machine: "intellij-linux-performance-aws-i-02", Mode: "", BuildType: "bt"},
		{Project: "petclinic", Branch: "master", Machine: "custom-agent", Mode: "split", BuildType: "bt"},
	}
	req := markersRequest{DB: "perfintDev", Table: "idea", Metrics: []string{"openProject", "indexing"}}
	series := chartSeries("ijperf-test", req, lanes)
	require.Len(t, series, 4, "two agents of one pool are one series")
	assert.Equal(t, "Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)", series[0].Machine)
	assert.Equal(t, "default", series[0].Mode)
	assert.Equal(t, "custom-agent", series[2].Machine)
	assert.Equal(t, "split", series[2].Mode)
}

func TestMarkersAskDetectiveForThePersonAndLocateTheLines(t *testing.T) {
	t.Parallel()
	var queries []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/incidents/markers", r.URL.Path)
		assert.Equal(t, "alice@example.com", claimsOf(t, r.Header.Get("X-Actor-Assertion"))["sub"])
		var q map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&q))
		queries = append(queries, q)
		w.Header().Set("Content-Type", "application/json")
		if q["cursor"] == nil {
			_, _ = w.Write([]byte(`{"items":[{"seriesIndex":0,"run":{"ci":"teamcity","buildId":"13","runKey":"13","observedAt":"2026-12-10T04:00:00Z"},` +
				`"key":"QI-1","status":"ACTIVE","health":"FAILING","role":"PRIMARY","markerKind":"OBSERVATION"}],"asOf":"x","nextCursor":"c1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"seriesIndex":0,"run":{"ci":"teamcity","buildId":"20","runKey":"20","observedAt":"2026-12-16T04:00:00Z"},` +
			`"key":"QI-1","status":"ACTIVE","health":"RECOVERED","role":"PRIMARY","markerKind":"RECOVERY"}],"asOf":"x"}`))
	}))
	t.Cleanup(server.Close)
	var since time.Time
	lanes := func(_ context.Context, db, table string, projects []string, from time.Time) ([]contract.ChartLane, error) {
		assert.Equal(t, []string{"petclinic"}, projects)
		since = from
		return []contract.ChartLane{{Project: "petclinic", Branch: "master", Machine: "intellij-linux-performance-aws-i-01", BuildType: "bt"}}, nil
	}
	producer := contract.Producer{Instance: "ijperf-test"}
	response := httptest.NewRecorder()
	MarkersHandler(config(server.URL), producer, lanes, asPerson("alice@example.com")).
		ServeHTTP(response, httptest.NewRequest(http.MethodPost, MarkersPath, strings.NewReader(markersBody)))

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, time.Unix(1_800_000_000, 0).AddDate(0, 0, -30), since)
	require.Len(t, queries, 2)
	assert.Len(t, queries[0]["series"], 1)
	var answer struct{ Items []chartMarker }
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Len(t, answer.Items, 2)
	assert.Equal(t, chartMarker{Project: "petclinic", Metric: "openProject", BuildID: "13", ObservedAt: "2026-12-10T04:00:00Z", Key: "QI-1",
		Status: "ACTIVE", Health: "FAILING", Role: "PRIMARY", MarkerKind: "OBSERVATION"}, answer.Items[0])
	assert.Equal(t, "RECOVERY", answer.Items[1].MarkerKind)
}

func TestMarkersRefuseAnUnboundedRequest(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	MarkersHandler(config("http://127.0.0.1:1"), contract.Producer{}, nil, asPerson("a")).
		ServeHTTP(response, httptest.NewRequest(http.MethodPost, MarkersPath, strings.NewReader(strings.Replace(markersBody, `"days":30`, `"days":0`, 1))))
	assert.Equal(t, http.StatusBadRequest, response.Code)
}
