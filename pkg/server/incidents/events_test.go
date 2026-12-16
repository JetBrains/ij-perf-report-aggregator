package incidents

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/meta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const webhookSecret = "a-webhook-secret-of-at-least-32-bytes"

type memoryStore struct{ byInvestigation map[string]int }

func (m *memoryStore) ByInvestigation(_ context.Context, id string) (int, bool, error) {
	analysis, found := m.byInvestigation[id]
	return analysis, found, nil
}

func (m *memoryStore) ByAnalysis(_ context.Context, analysisID int) (string, bool, error) {
	for investigation, analysis := range m.byInvestigation {
		if analysis == analysisID {
			return investigation, true, nil
		}
	}
	return "", false, nil
}

func (m *memoryStore) Save(_ context.Context, id string, analysisID int, _ string) error {
	m.byInvestigation[id] = analysisID
	return nil
}

type update struct {
	id   string
	body contract.InvestigationUpdate
}

func detectiveInvestigations(t *testing.T) (contract.Producer, *[]update) {
	t.Helper()
	var updates []update
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "Bearer producer", r.Header.Get("Authorization"))
		var body contract.InvestigationUpdate
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		updates = append(updates, update{strings.TrimPrefix(r.URL.Path, "/api/v1/sources/ijperf/investigations/"), body})
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return contract.Producer{URL: server.URL, Token: "producer", Client: server.Client()}, &updates
}

func requestEvent(operation string, withPrevious bool) string {
	previous := `,"before":{"value":12000,"n":8},"previousRun":{"ci":"teamcity","buildId":"12","runKey":"12","observedAt":"2026-12-09T04:00:00Z"}`
	if !withPrevious {
		previous = ""
	}
	return `{"eventId":"e-1","type":"incident.investigation_requested","key":"QI-1","version":3,"at":"2026-12-16T10:00:00Z",` +
		`"investigation":{"id":"inv-1","operation":"` + operation + `","linkId":"link-1","signal":{"type":"PERF_POINT","signalId":"p1"},` +
		`"observation":{"schemaVersion":1,"observationId":"o-1","source":"DETECTOR","kind":"REGRESSION","boundary":"EXACT",` +
		`"point":{"series":{"instance":"ijperf","db":"perfintDev","table":"idea","project":"petclinic","metric":"openProject","branch":"master",` +
		`"machine":"linux","mode":"default","buildType":"bt","unit":"ms","better":"LOWER","statistic":"median"},` +
		`"run":{"ci":"teamcity","buildId":"13","runKey":"13","observedAt":"2026-12-10T04:00:00Z"}},` +
		`"after":{"value":14400,"n":7}` + previous + `,"chartUrl":"https://ij-perf.labs.jb.gg/intellij/testsDev"}}}`
}

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(webhookSecret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func deliver(t *testing.T, dispatcher *Dispatcher, body, signature string) int {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, EventsPath, strings.NewReader(body))
	request.Header.Set("X-Detective-Signature", signature)
	response := httptest.NewRecorder()
	EventsHandler([]byte(webhookSecret), dispatcher).ServeHTTP(response, request)
	return response.Code
}

func TestAnInvestigationRunsAsOneLlmAnalysis(t *testing.T) {
	t.Parallel()
	producer, updates := detectiveInvestigations(t)
	var started []meta.LLMAnalysisRequest
	dispatcher := &Dispatcher{
		Producer: producer, Store: &memoryStore{byInvestigation: map[string]int{}}, DashboardURL: "https://ijperf",
		Start: func(_ context.Context, request meta.LLMAnalysisRequest) (int, error) {
			started = append(started, request)
			return 42, nil
		},
	}
	body := requestEvent("INVESTIGATE", true)
	require.Equal(t, http.StatusNoContent, deliver(t, dispatcher, body, sign(body)))
	require.Equal(t, http.StatusNoContent, deliver(t, dispatcher, body, sign(body)), "a redelivery")

	require.Len(t, started, 1, "a redelivered request does not start a second analysis")
	request := started[0]
	assert.Equal(t, "petclinic", request.Project)
	assert.Equal(t, "13", request.CurrentBuildId)
	assert.Equal(t, "12", request.PrevBuildId)
	assert.Equal(t, "14400", *request.CurrentValue)
	assert.Equal(t, "Detective QI-1", *request.UserName)
	assert.Equal(t, "perfintDev", *request.Db)
	require.Len(t, *updates, 2)
	assert.Equal(t, update{"inv-1", contract.InvestigationUpdate{State: "RUNNING", URL: "https://ijperf/analyses?analysis=42"}}, (*updates)[0])
}

func TestAnInvestigationReportsWhyItCannotRun(t *testing.T) {
	t.Parallel()
	producer, updates := detectiveInvestigations(t)
	dispatcher := &Dispatcher{
		Producer: producer, Store: &memoryStore{byInvestigation: map[string]int{}},
		Start: func(context.Context, meta.LLMAnalysisRequest) (int, error) { return 7, errors.New("TeamCity is down") },
	}
	for _, body := range []string{requestEvent("BISECT", true), requestEvent("INVESTIGATE", false), requestEvent("INVESTIGATE", true)} {
		require.Equal(t, http.StatusNoContent, deliver(t, dispatcher, body, sign(body)))
	}
	require.Len(t, *updates, 3)
	for _, u := range *updates {
		assert.Equal(t, "FAILED", u.body.State)
	}
	assert.Contains(t, (*updates)[0].body.Result, "Bisect")
	assert.Contains(t, (*updates)[1].body.Result, "no previous run")
	assert.Contains(t, (*updates)[2].body.Result, "TeamCity is down")
}

func TestEventsNeedDetectivesSignature(t *testing.T) {
	t.Parallel()
	body := requestEvent("INVESTIGATE", true)
	assert.Equal(t, http.StatusUnauthorized, deliver(t, &Dispatcher{}, body, "sha256=00"))
	assert.Equal(t, http.StatusUnauthorized, deliver(t, &Dispatcher{}, body, ""))
	other := `{"eventId":"e-2","type":"incident.changed","key":"QI-1","version":4,"at":"2026-12-16T10:00:00Z"}`
	assert.Equal(t, http.StatusNoContent, deliver(t, &Dispatcher{}, other, sign(other)), "other events need nothing")
}

func TestAFinishedAnalysisReportsItsResult(t *testing.T) {
	t.Parallel()
	producer, updates := detectiveInvestigations(t)
	comment := "The eager project model load regressed opening."
	dispatcher := &Dispatcher{
		Producer: producer, Store: &memoryStore{byInvestigation: map[string]int{"inv-1": 42}}, DashboardURL: "https://ijperf",
		Read: func(context.Context, int) (*meta.LlmAnalysisDetails, error) {
			return &meta.LlmAnalysisDetails{LlmComment: &comment, LlmGuiltyCommits: []string{"abc"}}, nil
		},
	}
	dispatcher.Finished(context.Background(), 42, meta.LlmAnalysisStateSuccess)
	dispatcher.Finished(context.Background(), 43, meta.LlmAnalysisStateSuccess)
	dispatcher.Finished(context.Background(), 42, meta.LlmAnalysisStateFailed)

	require.Len(t, *updates, 2, "an analysis of no incident reports nothing")
	assert.Equal(t, update{"inv-1", contract.InvestigationUpdate{
		State: "DONE", URL: "https://ijperf/analyses?analysis=42", Result: comment + "\nSuspected commits: abc",
	}}, (*updates)[0])
	assert.Equal(t, "FAILED", (*updates)[1].body.State)
}
