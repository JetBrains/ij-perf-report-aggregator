package degradation_detector

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReportState(t *testing.T) {
	t.Parallel()
	stored := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/meta/detectorReportState", r.URL.Path)
		report := r.URL.Query().Get("report")
		if r.Method == http.MethodPost {
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			body, _ := io.ReadAll(r.Body)
			stored[report] = string(body)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		state, ok := stored[report]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(state))
	}))
	t.Cleanup(server.Close)

	var state map[string][]string
	found, err := FetchReportState(server.URL, server.Client(), "a report", &state)
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, SaveReportState(server.URL, server.Client(), "a report", map[string][]string{"": {"a"}, "Owner": {"b", "c"}}))

	found, err = FetchReportState(server.URL, server.Client(), "a report", &state)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, map[string][]string{"": {"a"}, "Owner": {"b", "c"}}, state)
}

func TestReportStateErrors(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	var state []string
	_, err := FetchReportState(server.URL, server.Client(), "report", &state)
	require.ErrorContains(t, err, "500")
	require.ErrorContains(t, SaveReportState(server.URL, server.Client(), "report", state), "500")
}
