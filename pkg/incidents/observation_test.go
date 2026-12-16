package incidents

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestProducerFromEnv(t *testing.T) {
	t.Setenv("DETECTIVE_INCIDENTS_URL", "https://detective.example/")
	t.Setenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN", "")
	_, ok := ProducerFromEnv()
	assert.False(t, ok)

	t.Setenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN", "token")
	p, ok := ProducerFromEnv()
	assert.True(t, ok)
	assert.Equal(t, Producer{URL: "https://detective.example", Token: "token", Instance: "ijperf", CI: "teamcity"}, p)
}

func TestNewRunAndObservationID(t *testing.T) {
	t.Parallel()
	run := NewRun("teamcity", "13", "", time.UnixMilli(1765172800000))
	assert.Equal(t, Run{CI: "teamcity", BuildID: "13", RunKey: "13", ObservedAt: "2025-12-08T05:46:40Z", URL: TeamCityURL + "/viewLog.html?buildId=13"}, run)
	assert.Equal(t, ObservationID("p-", "a", "b"), ObservationID("p-", "a", "b"))
	assert.NotEqual(t, ObservationID("p-", "a", "b"), ObservationID("p-", "ab"))
}
