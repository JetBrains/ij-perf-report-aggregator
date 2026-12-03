package degradation_detector

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newSlackChannelsStub answers conversations.list with one page per cursor, and with a 429 for the first call.
func newSlackChannelsStub(t *testing.T, pages map[string]string) (*slack.Client, *[]string) {
	t.Helper()
	var cursors []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "public_channel", r.Form.Get("types"))
		assert.Equal(t, "true", r.Form.Get("exclude_archived"))
		if len(cursors) == 0 {
			cursors = append(cursors, "rate limited")
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		cursors = append(cursors, r.Form.Get("cursor"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pages[r.Form.Get("cursor")]))
	}))
	t.Cleanup(server.Close)
	return slack.New("token", slack.OptionAPIURL(server.URL+"/")), &cursors
}

func TestFindNonPublicSlackChannels(t *testing.T) {
	t.Parallel()
	api, cursors := newSlackChannelsStub(t, map[string]string{
		"":   `{"ok":true,"channels":[{"id":"C1","name":"java"},{"id":"C2","name":"other"}],"response_metadata":{"next_cursor":"p2"}}`,
		"p2": `{"ok":true,"channels":[{"id":"C3","name":"rust"}],"response_metadata":{"next_cursor":""}}`,
	})

	missing, err := findNonPublicSlackChannels(t.Context(), api, []string{"#rust", "java", "private-team", "", "C0123ABCDEF", "#a-typo"})

	require.NoError(t, err)
	assert.Equal(t, []string{"a-typo", "private-team"}, missing)
	assert.Equal(t, []string{"rate limited", "", "p2"}, *cursors)
}

func TestFindNonPublicSlackChannelsStopsWhenAllAreFound(t *testing.T) {
	t.Parallel()
	api, cursors := newSlackChannelsStub(t, map[string]string{
		"": `{"ok":true,"channels":[{"id":"C1","name":"java"}],"response_metadata":{"next_cursor":"p2"}}`,
	})

	missing, err := findNonPublicSlackChannels(t.Context(), api, []string{"java"})

	require.NoError(t, err)
	assert.Empty(t, missing)
	assert.Equal(t, []string{"rate limited", ""}, *cursors)
}

func TestFindNonPublicSlackChannelsReturnsSlackError(t *testing.T) {
	t.Parallel()
	api, _ := newSlackChannelsStub(t, map[string]string{"": `{"ok":false,"error":"missing_scope"}`})

	_, err := findNonPublicSlackChannels(t.Context(), api, []string{"java"})

	require.ErrorContains(t, err, "missing_scope")
}

func TestSlackFailures(t *testing.T) {
	t.Parallel()
	var failures slackFailureLog
	assert.Empty(t, failures.list())

	failures.record("rust", errors.New("not_in_channel"))
	failures.record("java", errors.New("rate_limited"))
	failures.record("java", errors.New("channel_not_found"))

	assert.Equal(t, []SlackFailure{
		{Channel: "java", Count: 2, Error: "channel_not_found"},
		{Channel: "rust", Count: 1, Error: "not_in_channel"},
	}, failures.list())
}
