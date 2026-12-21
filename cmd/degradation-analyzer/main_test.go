package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	detector "github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector/setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackendTokenGoesToTheBackendOnly(t *testing.T) {
	t.Parallel()
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Header.Get("Authorization")))
	})
	backend := httptest.NewServer(echo)
	t.Cleanup(backend.Close)
	other := httptest.NewServer(echo)
	t.Cleanup(other.Close)

	// what the server got as the Authorization header of a request, which may carry one of its own
	sent := func(client *http.Client, serverUrl string, authorization string) string {
		request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, serverUrl+"/api/meta/accidents", http.NoBody)
		require.NoError(t, err)
		if authorization != "" {
			request.Header.Set("Authorization", authorization)
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		assert.Equal(t, authorization, request.Header.Get("Authorization"), "the request of the caller is not changed")
		return string(body)
	}

	client := createHttpClient(backend.URL, "the-token")
	assert.Equal(t, "Bearer the-token", sent(client, backend.URL, ""))
	assert.Empty(t, sent(client, other.URL, ""), "Slack, GitHub and the hooks do not get the token")
	assert.Equal(t, "Bearer of-the-hook", sent(client, backend.URL, "Bearer of-the-hook"), "a credential of the request wins")

	assert.Empty(t, sent(createHttpClient(backend.URL, ""), backend.URL, ""), "without a token the requests carry no credential")
}

func TestUnitTestsWithoutSubscriberMessage(t *testing.T) {
	t.Parallel()
	text := unitTestsWithoutSubscriberMessage([]setting.UnitTestsWithoutSubscriber{
		{Owner: "IJPL Unit Tests", Tests: []string{"com.a.Test", "com.b.Test"}},
		{Owner: "", Tests: []string{"com.c.Test"}},
	}, "#fallback")

	assert.Equal(t, ":warning: 3 performance unit tests have no subscriber in ide-infrastructure-alerts, "+
		"so their alerts go to the fallback channel #fallback instead of the owner:\n"+
		"• `IJPL Unit Tests`: 2\n"+
		"• no owner: 1\n"+
		"The packages of the tests are in the thread. To route them, add an owner claim or a test name pattern to `subscribers/<team>/ij-perf.yaml`, or fix the owner of the tests.", text)
}

func TestUnitTestsWithoutSubscriberMessageIsEmptyWithoutTests(t *testing.T) {
	t.Parallel()
	assert.Empty(t, unitTestsWithoutSubscriberMessage(nil, "#fallback"))
	assert.Empty(t, unitTestsWithoutSubscriberReplies(nil))
}

func TestUnitTestsWithoutSubscriberMessageLimitsOwners(t *testing.T) {
	t.Parallel()
	groups := make([]setting.UnitTestsWithoutSubscriber, 0, maxReportedOwners+2)
	for i := range maxReportedOwners + 2 {
		groups = append(groups, setting.UnitTestsWithoutSubscriber{Owner: fmt.Sprintf("Owner %d", i), Tests: []string{"com.a.Test"}})
	}

	text := unitTestsWithoutSubscriberMessage(groups, "#fallback")

	assert.Contains(t, text, fmt.Sprintf(":warning: %d performance unit tests", maxReportedOwners+2))
	assert.Equal(t, maxReportedOwners, strings.Count(text, "\n• `Owner "))
	assert.Contains(t, text, "\n• and 2 more owners\n")
	assert.Len(t, unitTestsWithoutSubscriberReplies(groups), maxReportedOwners)
}

func TestUnreachableSlackChannelsMessage(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ":warning: The bot cannot post to 2 Slack channels of the alerts: `#a-typo`, `#private-team`\n"+
		"Such a channel is misspelled, archived, or private without the bot in it. "+
		"Fix the channel in ide-infrastructure-alerts or invite the bot to it. "+
		"A message that Slack rejects for such a channel goes to the fallback channel and is reported at the end of the run.",
		unreachableSlackChannelsMessage([]string{"a-typo", "private-team"}, true))
	assert.Contains(t, unreachableSlackChannelsMessage([]string{"private-team"}, false), "without the `groups:read` scope")
	assert.Empty(t, unreachableSlackChannelsMessage(nil, true))
}

func TestSlackFailuresMessage(t *testing.T) {
	t.Parallel()
	hint := "\nFor `channel_not_found` or `not_in_channel`, fix the channel in ide-infrastructure-alerts or invite the bot to the channel."

	assert.Equal(t, ":rotating_light: degradation-analyzer failed to send 3 Slack messages to their channels: "+
		"they went to the fallback channel #fallback instead.\n"+
		"• `#java`: 2, the last error is `channel_not_found`\n"+
		"• `#rust`: 1, the last error is `not_in_channel`"+hint,
		slackFailuresMessage([]detector.SlackFailure{
			{Channel: "java", Count: 2, Redirected: 2, Error: "channel_not_found"},
			{Channel: "rust", Count: 1, Redirected: 1, Error: "not_in_channel"},
		}, "#fallback"))

	assert.Equal(t, ":rotating_light: degradation-analyzer failed to send 4 Slack messages to their channels: "+
		"2 went to the fallback channel #fallback instead, and 2 are lost.\n"+
		"• `#java`: 3, the last error is `channel_not_found`, 1 lost\n"+
		"• `#rust`: 1, the last error is `invalid_auth`, 1 lost"+hint,
		slackFailuresMessage([]detector.SlackFailure{
			{Channel: "java", Count: 3, Redirected: 2, Error: "channel_not_found"},
			{Channel: "rust", Count: 1, Error: "invalid_auth"},
		}, "#fallback"))

	assert.Equal(t, ":rotating_light: degradation-analyzer failed to send 1 Slack messages to their channels: these alerts are lost.\n"+
		"• `#java`: 1, the last error is `channel_not_found`"+hint,
		slackFailuresMessage([]detector.SlackFailure{{Channel: "java", Count: 1, Error: "channel_not_found"}}, ""))
}

func TestUnitTestsWithoutSubscriberReplies(t *testing.T) {
	t.Parallel()
	replies := unitTestsWithoutSubscriberReplies([]setting.UnitTestsWithoutSubscriber{
		{Owner: "IJPL Unit Tests", Tests: []string{
			"com.b.OneTest.test - a subtest v1.2", "com.a.codeInsight.FirstTest.test", "com.a.codeInsight.SecondTest#test", "com.a.OtherTest.test",
		}},
		{Owner: "", Tests: []string{"jetbrainsd.bootstrap_cold", "kubernetes-goland-server/codeSearch", "NoPackageTest.test"}},
	})

	assert.Equal(t, []string{
		"`IJPL Unit Tests`: 4\n• `com.a.codeInsight`: 2\n• `com.a`: 1\n• `com.b`: 1",
		"no owner: 3\n• `NoPackageTest.test`: 1\n• `jetbrainsd.bootstrap_cold`: 1\n• `kubernetes-goland-server/codeSearch`: 1",
	}, replies)
}

func TestUnitTestsWithoutSubscriberRepliesLimitPackages(t *testing.T) {
	t.Parallel()
	tests := make([]string, 0, maxReportedPackages+3)
	for i := range maxReportedPackages + 3 {
		tests = append(tests, fmt.Sprintf("com.p%d.Test.test", i))
	}

	replies := unitTestsWithoutSubscriberReplies([]setting.UnitTestsWithoutSubscriber{{Owner: "Owner", Tests: tests}})

	assert.Equal(t, maxReportedPackages, strings.Count(replies[0], "\n• `com.p"))
	assert.True(t, strings.HasSuffix(replies[0], "\n• and 3 more packages"), replies[0])
}
