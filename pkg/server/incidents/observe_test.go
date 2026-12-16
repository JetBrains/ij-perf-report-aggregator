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

const pointBody = `{"db":"perfintDev","table":"idea","project":"petclinic","metric":"openProject","branch":"master",
	"machine":"intellij-linux-performance-aws-i-0abc","mode":"","buildId":13,"previousBuildId":12,
	"chartUrl":"http://localhost:5175/intellij/testsDev?project=petclinic"}`

var pointRuns = map[uint64]contract.PointRun{
	13: {BuildID: 13, BuildType: "ijperf.idea", ObservedAt: time.UnixMilli(1765172800000), Value: 130},
	12: {BuildID: 12, BuildType: "ijperf.idea", ObservedAt: time.UnixMilli(1765086400000), Value: 100},
}

func lookup(runs map[uint64]contract.PointRun, seen *contract.PointQuery) contract.RunLookup {
	return func(_ context.Context, q contract.PointQuery) (map[uint64]contract.PointRun, error) {
		if seen != nil {
			*seen = q
		}
		return runs, nil
	}
}

func producerFor(t *testing.T, status int, answer string) (contract.Producer, *[]contract.Observation) {
	t.Helper()
	var stored []contract.Observation
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var o contract.Observation
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&o))
		assert.Equal(t, "Bearer producer", r.Header.Get("Authorization"))
		assert.Equal(t, "/api/v1/sources/ijperf/observations/"+o.ObservationID, r.URL.Path)
		stored = append(stored, o)
		w.WriteHeader(status)
		if answer == "" {
			answer = `{"observationId":"` + o.ObservationID + `","signalId":"p7"}`
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return contract.Producer{URL: server.URL, Token: "producer", Instance: "ijperf-test", CI: "teamcity", Client: server.Client()}, &stored
}

func observe(t *testing.T, producer contract.Producer, body string) *httptest.ResponseRecorder {
	t.Helper()
	return observeWith(t, producer, lookup(pointRuns, nil), body)
}

func observeWith(t *testing.T, producer contract.Producer, runs contract.RunLookup, body string) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	ObserveHandler(config("unused"), producer, runs, asPerson("alice@example.com")).
		ServeHTTP(response, httptest.NewRequest(http.MethodPost, ObservePath, strings.NewReader(body)))
	return response
}

func TestObserveStoresTheChartPoint(t *testing.T) {
	t.Parallel()
	producer, stored := producerFor(t, http.StatusOK, "")
	var seen contract.PointQuery
	response := observeWith(t, producer, lookup(pointRuns, &seen), pointBody)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, contract.PointQuery{
		DB: "perfintDev", Table: "idea", Project: "petclinic", Metric: "openProject", Branch: "master",
		Machine: "intellij-linux-performance-aws-i-0abc", BuildIDs: []uint64{13, 12},
	}, seen, "the run is read on the machine of the point")
	assert.Contains(t, response.Body.String(), `"signalId":"p7"`)
	require.Len(t, *stored, 1)
	o := (*stored)[0]
	assert.Equal(t, "MANUAL", o.Source)
	assert.Equal(t, "REGRESSION", o.Kind)
	assert.Equal(t, "EXACT", o.Boundary)
	assert.Equal(t, "Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)", o.Point.Series.Machine, "the lane of the recovery checks")
	assert.Equal(t, "default", o.Point.Series.Mode)
	assert.Equal(t, "13", o.Point.Run.BuildID)
	assert.Equal(t, "ijperf.idea", o.Point.Series.BuildType)
	assert.Equal(t, contract.Estimate{Value: 130, N: 1}, o.After)
	assert.Equal(t, "12", o.PreviousRun.BuildID)
	assert.Equal(t, contract.Estimate{Value: 100, N: 1}, *o.Before)
	assert.True(t, strings.HasPrefix(o.ObservationID, "ijperf-manual-"))

	assert.Equal(t, "http://localhost:5175/intellij/testsDev?branch=master&machine=Linux+EC2+C6id.8xlarge+%2832+vCPU+Xeon%2C+64+GB%29&measure=openProject&mode=default&project=petclinic", o.ChartURL)

	otherView := strings.Replace(pointBody, "testsDev?project=petclinic", "testsDev?project=petclinic&point=13&timeRange=3M", 1)
	observe(t, producer, otherView)
	assert.Equal(t, o, (*stored)[1], "the same point seen with other view state is the same observation")
}

func TestObserveWithoutThePreviousRun(t *testing.T) {
	t.Parallel()
	producer, stored := producerFor(t, http.StatusOK, "")
	body := strings.Replace(pointBody, `,"previousBuildId":12`, "", 1)
	require.Equal(t, http.StatusOK, observe(t, producer, body).Code)
	o := (*stored)[0]
	assert.Equal(t, "UNKNOWN", o.Boundary)
	assert.Equal(t, "UNKNOWN", o.Kind)
	assert.Nil(t, o.PreviousRun)
}

func TestObservePassesDetectiveRefusals(t *testing.T) {
	t.Parallel()
	producer, _ := producerFor(t, http.StatusConflict, `{"code":"observation_conflict","message":"changed"}`)
	response := observe(t, producer, pointBody)
	assert.Equal(t, http.StatusConflict, response.Code)
	assert.JSONEq(t, `{"code":"observation_conflict","message":"changed"}`, response.Body.String())
}

func TestObserveRefusesAnIncompletePoint(t *testing.T) {
	t.Parallel()
	producer, stored := producerFor(t, http.StatusOK, "")
	for _, body := range []string{
		strings.Replace(pointBody, `"buildId":13`, `"buildId":0`, 1),
		strings.Replace(pointBody, `"chartUrl":"http://localhost:5175/intellij/testsDev?project=petclinic"`, `"chartUrl":"javascript:x"`, 1),
		strings.Replace(pointBody, `"db"`, `"unknown":1,"db"`, 1),
	} {
		assert.Equal(t, http.StatusBadRequest, observe(t, producer, body).Code, body)
	}
	assert.Empty(t, *stored)
}

func TestObserveAnUnknownRun(t *testing.T) {
	t.Parallel()
	producer, stored := producerFor(t, http.StatusOK, "")
	response := observeWith(t, producer, lookup(map[uint64]contract.PointRun{}, nil), pointBody)
	assert.Equal(t, http.StatusNotFound, response.Code)
	assert.Empty(t, *stored)
}

func TestPointAnswersTheObservationWithoutStoringIt(t *testing.T) {
	t.Parallel()
	producer, stored := producerFor(t, http.StatusOK, "")
	response := httptest.NewRecorder()
	PointHandler(config("unused"), producer, lookup(pointRuns, nil), asPerson("alice@example.com")).
		ServeHTTP(response, httptest.NewRequest(http.MethodPost, PointPath, strings.NewReader(pointBody)))

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var o contract.Observation
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &o))
	assert.Equal(t, "ijperf-test", o.Point.Series.Instance)
	assert.Equal(t, "Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)", o.Point.Series.Machine)
	assert.Equal(t, "ijperf.idea", o.Point.Series.BuildType)
	assert.Empty(t, *stored)
}

func TestKindOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "REGRESSION", kindOf(100, 130, "LOWER"))
	assert.Equal(t, "IMPROVEMENT", kindOf(100, 130, "HIGHER"))
	assert.Equal(t, "NEUTRAL", kindOf(100, 100, "LOWER"))
}
