package degradation_detector

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testObservationConfig = ObservationConfig{URL: "http://detective", Token: "producer", Instance: "ijperf-test", CI: "teamcity"}

func observedDegradation(db string) DegradationWithSettings {
	data := queryResult{
		timestamps: []int64{1765000000000, 1765086400000, 1765172800000},
		values:     []int{100, 100, 130},
		builds:     []string{"b1", "b2", "b3"},
		buildTypes: []string{"bt", "bt", "bt"},
		buildIDs:   []string{"11", "12", "13"},
	}
	d := Degradation{Build: "b3", timestamp: 1765172800000, medianValues: CenterValues{previousValue: 100, newValue: 130}, IsDegradation: true}
	d.run = locateRun(data, d)
	settings := PerformanceSettings{Db: db, Table: "idea", Project: "petclinic", BaseSettings: BaseSettings{Metric: "openProject", Branch: "master", Machine: "intellij-linux-performance-aws-%"}}
	return DegradationWithSettings{Details: d, Settings: settings}
}

func TestLocateRun(t *testing.T) {
	t.Parallel()
	run := observedDegradation("perfintDev").Details.run
	require.NotNil(t, run)
	assert.Equal(t, "13", run.buildID)
	assert.Equal(t, 2, run.before)
	assert.Equal(t, 1, run.after)
	require.NotNil(t, run.previous)
	assert.Equal(t, "12", run.previous.buildID)

	assert.Nil(t, locateRun(queryResult{timestamps: []int64{1}, values: []int{1}, builds: []string{"x"}, buildTypes: []string{"bt"}, buildIDs: []string{"1"}},
		Degradation{Build: "b3", timestamp: 1}))
}

func TestObservationOfAStep(t *testing.T) {
	t.Parallel()
	o, ok := observationOf(observedDegradation("perfintDev"), testObservationConfig)
	require.True(t, ok)
	assert.Equal(t, "REGRESSION", o.Kind)
	assert.Equal(t, "EXACT", o.Boundary)
	assert.Equal(t, observationSeries{
		Instance: "ijperf-test", DB: "perfintDev", Table: "idea", Project: "petclinic", Metric: "openProject", Branch: "master",
		Machine: "intellij-linux-performance-aws-%", Mode: "default", BuildType: "bt", Unit: "ms", Better: "LOWER", Statistic: "median",
	}, o.Point.Series)
	assert.Equal(t, "13", o.Point.Run.BuildID)
	assert.Equal(t, "2025-12-08T05:46:40Z", o.Point.Run.ObservedAt)
	assert.Empty(t, o.Point.Run.BuildNumber)
	assert.Equal(t, "12", o.PreviousRun.BuildID)
	assert.Equal(t, observationEstimate{Value: 100, N: 2}, *o.Before)
	assert.Equal(t, observationEstimate{Value: 130, N: 1}, o.After)
	assert.Equal(t, "change-point", o.Method)
	assert.True(t, strings.HasPrefix(o.ChartURL, "https://ij-perf.labs.jb.gg/"), o.ChartURL)

	again, _ := observationOf(observedDegradation("perfintDev"), testObservationConfig)
	assert.Equal(t, o.ObservationID, again.ObservationID, "the id names the series and the run")
}

func TestObservationOfPerfintNamesTheBuildNumber(t *testing.T) {
	t.Parallel()
	o, ok := observationOf(observedDegradation("perfint"), testObservationConfig)
	require.True(t, ok)
	assert.Equal(t, "13", o.Point.Run.BuildID)
	assert.Equal(t, "b3", o.Point.Run.BuildNumber)
	assert.Equal(t, "b2", o.PreviousRun.BuildNumber)
}

func TestObservationOfTheFirstRunHasNoBoundary(t *testing.T) {
	t.Parallel()
	d := observedDegradation("perfintDev")
	d.Details.run.previous, d.Details.run.before = nil, 0
	o, ok := observationOf(d, testObservationConfig)
	require.True(t, ok)
	assert.Equal(t, "UNKNOWN", o.Boundary)
	assert.Nil(t, o.Before)
	assert.Nil(t, o.PreviousRun)
}

func TestObservationOfAnUnknownRun(t *testing.T) {
	t.Parallel()
	d := observedDegradation("perfintDev")
	d.Details.run = nil
	_, ok := observationOf(d, testObservationConfig)
	assert.False(t, ok)
}

func TestPublishObservations(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var paths []string
	var bodies []Observation
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "Bearer producer", r.Header.Get("Authorization"))
		data, _ := io.ReadAll(r.Body)
		var o Observation
		assert.NoError(t, json.Unmarshal(data, &o))
		mu.Lock()
		paths, bodies = append(paths, r.URL.Path), append(bodies, o)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"observationId":"` + o.ObservationID + `","signalId":"p1"}`))
	}))
	t.Cleanup(server.Close)

	config := testObservationConfig
	config.URL = server.URL
	ch := make(chan DegradationWithSettings, 2)
	ch <- observedDegradation("perfintDev")
	unknown := observedDegradation("perfintDev")
	unknown.Details.run = nil
	ch <- unknown
	close(ch)
	PublishObservations(ch, server.Client(), config)

	require.Len(t, bodies, 1)
	assert.Equal(t, "/api/v1/sources/ijperf/observations/"+bodies[0].ObservationID, paths[0])
}

func TestObservationConfigFromEnv(t *testing.T) {
	t.Setenv("DETECTIVE_INCIDENTS_URL", "https://detective.example/")
	t.Setenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN", "")
	_, ok := ObservationConfigFromEnv()
	assert.False(t, ok)

	t.Setenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN", "token")
	config, ok := ObservationConfigFromEnv()
	assert.True(t, ok)
	assert.Equal(t, ObservationConfig{URL: "https://detective.example", Token: "token", Instance: "ijperf", CI: "teamcity"}, config)
}
