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

// slackChannelsCall is one request of conversations.list.
type slackChannelsCall struct{ types, cursor string }

// newSlackChannelsStub answers conversations.list with the page of the requested types and cursor, and with a 429
// for the first call.
func newSlackChannelsStub(t *testing.T, pages map[slackChannelsCall]string) (*slack.Client, *[]slackChannelsCall) {
	t.Helper()
	var calls []slackChannelsCall
	rateLimited := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "true", r.Form.Get("exclude_archived"))
		if !rateLimited {
			rateLimited = true
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		call := slackChannelsCall{r.Form.Get("types"), r.Form.Get("cursor")}
		calls = append(calls, call)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(pages[call]))
	}))
	t.Cleanup(server.Close)
	return slack.New("token", slack.OptionAPIURL(server.URL+"/")), &calls
}

const (
	allSlackChannels    = "public_channel,private_channel"
	publicSlackChannels = "public_channel"
)

func TestFindUnreachableSlackChannels(t *testing.T) {
	t.Parallel()
	api, calls := newSlackChannelsStub(t, map[slackChannelsCall]string{
		{allSlackChannels, ""}:   `{"ok":true,"channels":[{"id":"C1","name":"java"},{"id":"G2","name":"private-team"}],"response_metadata":{"next_cursor":"p2"}}`,
		{allSlackChannels, "p2"}: `{"ok":true,"channels":[{"id":"C3","name":"rust"}],"response_metadata":{"next_cursor":""}}`,
	})

	unreachable, privateKnown, err := findUnreachableSlackChannels(t.Context(), api,
		[]string{"#rust", "java", "private-team", "private-without-bot", "", "C0123ABCDEF", "#a-typo"})

	require.NoError(t, err)
	assert.True(t, privateKnown)
	assert.Equal(t, []string{"a-typo", "private-without-bot"}, unreachable)
	assert.Equal(t, []slackChannelsCall{{allSlackChannels, ""}, {allSlackChannels, "p2"}}, *calls)
}

func TestFindUnreachableSlackChannelsStopsWhenAllAreFound(t *testing.T) {
	t.Parallel()
	api, calls := newSlackChannelsStub(t, map[slackChannelsCall]string{
		{allSlackChannels, ""}: `{"ok":true,"channels":[{"id":"C1","name":"java"}],"response_metadata":{"next_cursor":"p2"}}`,
	})

	unreachable, _, err := findUnreachableSlackChannels(t.Context(), api, []string{"java"})

	require.NoError(t, err)
	assert.Empty(t, unreachable)
	assert.Equal(t, []slackChannelsCall{{allSlackChannels, ""}}, *calls)
}

func TestFindUnreachableSlackChannelsWithoutThePrivateScope(t *testing.T) {
	t.Parallel()
	api, calls := newSlackChannelsStub(t, map[slackChannelsCall]string{
		{allSlackChannels, ""}:    `{"ok":false,"error":"missing_scope","needed":"groups:read"}`,
		{publicSlackChannels, ""}: `{"ok":true,"channels":[{"id":"C1","name":"java"}],"response_metadata":{"next_cursor":""}}`,
	})

	unreachable, privateKnown, err := findUnreachableSlackChannels(t.Context(), api, []string{"java", "private-team"})

	require.NoError(t, err)
	assert.False(t, privateKnown)
	assert.Equal(t, []string{"private-team"}, unreachable)
	assert.Equal(t, []slackChannelsCall{{allSlackChannels, ""}, {publicSlackChannels, ""}}, *calls)
}

func TestFindUnreachableSlackChannelsReturnsSlackError(t *testing.T) {
	t.Parallel()
	api, _ := newSlackChannelsStub(t, map[slackChannelsCall]string{{allSlackChannels, ""}: `{"ok":false,"error":"invalid_auth"}`})

	_, _, err := findUnreachableSlackChannels(t.Context(), api, []string{"java"})

	require.ErrorContains(t, err, "invalid_auth")
}

func TestSlackFailures(t *testing.T) {
	t.Parallel()
	var failures slackFailureLog
	assert.Empty(t, failures.list())

	failures.record("rust", errors.New("not_in_channel"), false)
	failures.record("java", errors.New("rate_limited"), false)
	failures.record("java", errors.New("channel_not_found"), true)

	assert.Equal(t, []SlackFailure{
		{Channel: "java", Count: 2, Redirected: 1, Error: "channel_not_found"},
		{Channel: "rust", Count: 1, Error: "not_in_channel"},
	}, failures.list())
}
