package degradation_detector

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hookTestSettings(project string) PerformanceSettings {
	return PerformanceSettings{
		Db:          "perfintDev",
		Table:       "air",
		Project:     project,
		Machine:     "intellij-linux-performance-aws-%",
		Metric:      "open.XL.coverRemovedMs",
		Branch:      "master",
		Channel:     "ij-air-perf",
		ProductLink: "air",
	}
}

func hookTestDegradation() Degradation {
	return Degradation{
		Build:         "1090164265",
		timestamp:     time.Date(2026, 10, 14, 3, 0, 0, 0, time.UTC).UnixMilli(),
		medianValues:  CenterValues{previousValue: 3000, newValue: 4500},
		IsDegradation: true,
	}
}

func hookTestHook(urlEnv string) Hook {
	return Hook{Name: "test", Channel: "ij-air-perf", URLEnv: urlEnv, TokenEnv: urlEnv + "_TOKEN", AuthScheme: "ApiKey"}
}

type hookStub struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   [][]byte
}

// newHookStub answers with failStatus for the first failedCalls calls, then with 200.
func newHookStub(t *testing.T, failedCalls int, failStatus int) (*httptest.Server, *hookStub) {
	t.Helper()
	stub := &hookStub{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stub.mu.Lock()
		stub.requests = append(stub.requests, r)
		stub.bodies = append(stub.bodies, body)
		calls := len(stub.requests)
		stub.mu.Unlock()
		if calls <= failedCalls {
			w.WriteHeader(failStatus)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server, stub
}

func (s *hookStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func TestHookMatchesTheChannelOfTheTeam(t *testing.T) {
	t.Parallel()
	hook := hookTestHook("X")
	assert.True(t, hook.matches(hookTestSettings("air/long-session/XL")))
	assert.True(t, hook.matches(hookTestSettings("other/project")), "the channel alone selects")
	withHash := hookTestSettings("air/long-session/XL")
	withHash.Channel = "#ij-air-perf"
	assert.True(t, hook.matches(withHash), "a channel with #")
	other := hookTestSettings("air/long-session/XL")
	other.Channel = "ij-idea-perf"
	assert.False(t, hook.matches(other), "another team")
}

func TestHookOnlySettingsPostNoSlackMessageAndKeepTheirHook(t *testing.T) {
	t.Parallel()
	settings := hookTestSettings("air/long-session/XL")
	settings.HookOnly = true
	assert.Empty(t, settings.SlackChannel(), "no channel for the missing data and the merge of the Slack messages")
	assert.Empty(t, settings.CreateSlackMessage(hookTestDegradation()).Channel, "SendDegradationsToSlack skips a message with no channel")
	assert.True(t, hookTestHook("X").matches(settings), "the hook of the channel still gets the degradation")
}

func TestHookFiltersNarrowTheChannel(t *testing.T) {
	t.Parallel()
	hook := hookTestHook("X")
	hook.Db, hook.Table, hook.ProjectPrefix, hook.Branch, hook.MetricPrefix = "perfintDev", "air", "air/", "master", "open."
	assert.True(t, hook.matches(hookTestSettings("air/long-session/XL")))
	merged, ok := hookTestSettings("idea/indexing").MergeAnother(hookTestSettings("air/long-session/XL")).(PerformanceSettings)
	require.True(t, ok)
	assert.True(t, hook.matches(merged), "a merged degradation")
	for name, change := range map[string]func(*PerformanceSettings){
		"another database": func(s *PerformanceSettings) { s.Db = "perfint" },
		"another table":    func(s *PerformanceSettings) { s.Table = "idea" },
		"another project":  func(s *PerformanceSettings) { s.Project = "idea/indexing" },
		"another branch":   func(s *PerformanceSettings) { s.Branch = "263" },
		"another metric":   func(s *PerformanceSettings) { s.Metric = "heap.XL.heapLive.MiB" },
	} {
		settings := hookTestSettings("air/long-session/XL")
		change(&settings)
		assert.False(t, hook.matches(settings), name)
	}
}

func TestHookAuthorization(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "ApiKey t", Hook{AuthScheme: "ApiKey"}.authorization("t"))
	assert.Equal(t, "Bearer t", Hook{}.authorization("t"))
}

func TestNewHookEvent(t *testing.T) {
	t.Parallel()
	event := newHookEvent(hookTestSettings("air/long-session/XL"), hookTestDegradation())

	assert.Equal(t, "air/long-session/XL/open.XL.coverRemovedMs:1090164265", event.EventID)
	assert.Equal(t, "degradation", event.Kind)
	assert.Equal(t, "ij-perf", event.Source)
	assert.Equal(t, "air", event.Table)
	assert.Equal(t, "default", event.Mode)
	assert.Equal(t, "2026-10-14T03:00:00Z", event.Date)
	assert.InDelta(t, 3000, event.PreviousValue, 0)
	assert.InDelta(t, 4500, event.NewValue, 0)
	assert.InDelta(t, 50, event.ChangePercent, 0.001)
	assert.Contains(t, event.ChartURL, "https://ij-perf.labs.jb.gg/air/testsDev?")
	assert.Contains(t, event.ChartURL, "measure=open.XL.coverRemovedMs")
	assert.Contains(t, event.ChartURL, "point=1090164265")
	assert.NotContains(t, event.ChartURL, "|")
	assert.Contains(t, event.ReportURL, "https://ij-perf.labs.jb.gg/degradations/report?")
}

func TestSlackLinkURL(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "https://example.com/a?b=c", slackLinkURL("<https://example.com/a?b=c|See charts>"))
	assert.Equal(t, "https://example.com", slackLinkURL("<https://example.com>"))
	assert.Equal(t, "plain text", slackLinkURL("plain text"))
}

func TestSendHookEventPostsTheEventWithTheAuthorization(t *testing.T) {
	t.Parallel()
	server, stub := newHookStub(t, 0, 0)
	event := newHookEvent(hookTestSettings("air/long-session/XL"), hookTestDegradation())

	require.NoError(t, sendHookEvent(context.Background(), server.Client(), server.URL, "ApiKey secret", event, time.Millisecond))

	require.Equal(t, 1, stub.count())
	assert.Equal(t, http.MethodPost, stub.requests[0].Method)
	assert.Equal(t, "ApiKey secret", stub.requests[0].Header.Get("Authorization"))
	assert.Equal(t, "application/json", stub.requests[0].Header.Get("Content-Type"))
	var sent HookEvent
	require.NoError(t, json.Unmarshal(stub.bodies[0], &sent))
	assert.Equal(t, event, sent)
}

func TestSendHookEventRetriesAServerErrorAndRateLimit(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
		server, stub := newHookStub(t, 2, status)
		require.NoError(t, sendHookEvent(context.Background(), server.Client(), server.URL, "ApiKey s", HookEvent{EventID: "e"}, time.Millisecond))
		assert.Equal(t, 3, stub.count(), "status %d", status)
	}
	server, stub := newHookStub(t, 100, http.StatusBadGateway)
	require.Error(t, sendHookEvent(context.Background(), server.Client(), server.URL, "ApiKey s", HookEvent{EventID: "e"}, time.Millisecond))
	assert.Equal(t, maxHookAttempts, stub.count())
}

func TestSendHookEventDoesNotRetryAClientError(t *testing.T) {
	t.Parallel()
	server, stub := newHookStub(t, 100, http.StatusUnauthorized)

	require.Error(t, sendHookEvent(context.Background(), server.Client(), server.URL, "ApiKey wrong", HookEvent{EventID: "e"}, time.Millisecond))

	assert.Equal(t, 1, stub.count())
}

func TestSendDegradationsToHooksSendsOnlyMatchingAndConfigured(t *testing.T) {
	server, stub := newHookStub(t, 0, 0)
	t.Setenv("TEST_HOOK_URL", server.URL)
	t.Setenv("TEST_HOOK_URL_TOKEN", "secret")
	hooks := []Hook{
		hookTestHook("TEST_HOOK_URL"),
		// Its variables are not set, so it sends nothing.
		hookTestHook("TEST_HOOK_UNSET"),
	}

	degradations := make(chan DegradationWithSettings, 2)
	degradations <- DegradationWithSettings{Details: hookTestDegradation(), Settings: hookTestSettings("air/long-session/XL")}
	otherTeam := hookTestSettings("idea/indexing")
	otherTeam.Channel = "ij-idea-perf"
	degradations <- DegradationWithSettings{Details: hookTestDegradation(), Settings: otherTeam}
	close(degradations)

	SendDegradationsToHooks(degradations, server.Client(), hooks)

	require.Equal(t, 1, stub.count())
	assert.Equal(t, "ApiKey secret", stub.requests[0].Header.Get("Authorization"))
}

func TestSendDegradationsToHooksWithoutHooksDrainsTheChannel(t *testing.T) {
	t.Parallel()
	degradations := make(chan DegradationWithSettings, 1)
	degradations <- DegradationWithSettings{Details: hookTestDegradation(), Settings: hookTestSettings("air/long-session/XL")}
	close(degradations)

	SendDegradationsToHooks(degradations, http.DefaultClient, nil)

	_, open := <-degradations
	assert.False(t, open)
}

type fallBackStub struct {
	mu            sync.Mutex
	metrics       []string
	contextErrors []error
}

func (f *fallBackStub) fallBack(ctx context.Context, _ *http.Client, settings PerformanceSettings, _ Degradation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metrics = append(f.metrics, settings.Metric)
	f.contextErrors = append(f.contextErrors, ctx.Err())
}

func hookOnlyTestDegradations(metrics ...string) chan DegradationWithSettings {
	degradations := make(chan DegradationWithSettings, len(metrics)+1)
	for _, metric := range metrics {
		settings := hookTestSettings("air/long-session/XL")
		settings.Metric = metric
		settings.HookOnly = true
		degradations <- DegradationWithSettings{Details: hookTestDegradation(), Settings: settings}
	}
	plain := hookTestSettings("air/long-session/XL")
	plain.Metric = "plain"
	degradations <- DegradationWithSettings{Details: hookTestDegradation(), Settings: plain}
	close(degradations)
	return degradations
}

func TestAHookOnlyDegradationGoesToSlackWhenItsHookFails(t *testing.T) {
	server, stub := newHookStub(t, 1, http.StatusUnauthorized)
	t.Setenv("TEST_FAILING_HOOK_URL", server.URL)
	t.Setenv("TEST_FAILING_HOOK_URL_TOKEN", "secret")
	var fallBack fallBackStub

	sendDegradationsToHooks(hookOnlyTestDegradations("a", "b"), server.Client(), []Hook{hookTestHook("TEST_FAILING_HOOK_URL")}, hookTimeout, fallBack.fallBack)

	assert.Equal(t, 1, stub.count(), "a 401 is not retried")
	assert.ElementsMatch(t, []string{"a", "b"}, fallBack.metrics, "the settings without HookOnly have their own Slack message")
	assert.Equal(t, []error{nil, nil}, fallBack.contextErrors, "the fallback gets a live context")
}

func TestTheFallbackOfAHangingHookGetsALiveContext(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})
	t.Setenv("TEST_HANGING_HOOK_URL", server.URL)
	t.Setenv("TEST_HANGING_HOOK_URL_TOKEN", "secret")
	var fallBack fallBackStub

	sendDegradationsToHooks(hookOnlyTestDegradations("a"), server.Client(), []Hook{hookTestHook("TEST_HANGING_HOOK_URL")}, 100*time.Millisecond, fallBack.fallBack)

	assert.Equal(t, []string{"a"}, fallBack.metrics)
	assert.Equal(t, []error{nil}, fallBack.contextErrors, "the attempts used up the deadline of the hook, not of the fallback")
}

func TestAHookOnlyDegradationGoesToSlackWithoutAConfiguredHook(t *testing.T) {
	t.Parallel()
	var fallBack fallBackStub

	sendDegradationsToHooks(hookOnlyTestDegradations("a"), http.DefaultClient, []Hook{hookTestHook("TEST_HOOK_NEVER_SET")}, hookTimeout, fallBack.fallBack)

	assert.Equal(t, []string{"a"}, fallBack.metrics)
}

func TestADeliveredHookOnlyDegradationPostsNoSlackMessage(t *testing.T) {
	server, stub := newHookStub(t, 0, 0)
	t.Setenv("TEST_OK_HOOK_URL", server.URL)
	t.Setenv("TEST_OK_HOOK_URL_TOKEN", "secret")
	var fallBack fallBackStub

	sendDegradationsToHooks(hookOnlyTestDegradations("a"), server.Client(), []Hook{hookTestHook("TEST_OK_HOOK_URL")}, hookTimeout, fallBack.fallBack)

	assert.Equal(t, 1, stub.count())
	assert.Empty(t, fallBack.metrics)
}

// A nightly series with a step of 50 % goes through detection and merging, as in the analyzer, and reaches the hook.
// The same series without the step sends nothing.
func TestADegradationOfANightlySeriesReachesTheHook(t *testing.T) {
	server, stub := newHookStub(t, 0, 0)
	t.Setenv("TEST_E2E_HOOK_URL", server.URL)
	t.Setenv("TEST_E2E_HOOK_URL_TOKEN", "secret")
	hooks := []Hook{hookTestHook("TEST_E2E_HOOK_URL")}

	series := func(step float64) QueryResultWithSettings {
		nights := 20
		result := queryResult{}
		for i := range nights {
			value := 3000.0
			if i >= nights-6 {
				value *= 1 + step
			}
			// A small, fixed noise, so the test does not depend on a random seed.
			result.values = append(result.values, int(value)+[]int{-40, 25, -10, 35, -20, 5}[i%6])
			result.builds = append(result.builds, strconv.Itoa(1000+i))
			result.timestamps = append(result.timestamps, time.Date(2026, 10, 1+i, 3, 0, 0, 0, time.UTC).UnixMilli())
		}
		settings := hookTestSettings("air/long-session/XL")
		settings.AnalysisSettings = AnalysisSettings{ReportType: DegradationEvent, MedianDifferenceThreshold: 15, EffectSizeThreshold: 2}
		return QueryResultWithSettings{queryResult: result, Settings: settings}
	}

	for _, c := range []struct {
		step     float64
		expected int
	}{{0, 0}, {0.5, 1}} {
		data := make(chan QueryResultWithSettings, 1)
		data <- series(c.step)
		close(data)
		before := stub.count()

		SendDegradationsToHooks(MergeDegradations(InferDegradations(data)), server.Client(), hooks)

		require.Equal(t, c.expected, stub.count()-before, "step %v", c.step)
	}
	var event HookEvent
	require.NoError(t, json.Unmarshal(stub.bodies[0], &event))
	assert.Equal(t, "degradation", event.Kind)
	assert.Equal(t, "1014", event.Build, "the first build after the step")
	assert.InDelta(t, 50, event.ChangePercent, 3)
}

func TestAStepReachesTheHookOnItsFirstNight(t *testing.T) {
	server, stub := newHookStub(t, 0, 0)
	t.Setenv("TEST_STEP_HOOK_URL", server.URL)
	t.Setenv("TEST_STEP_HOOK_URL_TOKEN", "secret")

	result := queryResult{}
	for i, value := range []int{560, 532, 548, 571, 540, 555, 566, 538, 549, 561, 11100} {
		result.values = append(result.values, value)
		result.builds = append(result.builds, strconv.Itoa(2000+i))
		result.timestamps = append(result.timestamps, time.Date(2026, 11, 10+i, 3, 0, 0, 0, time.UTC).UnixMilli())
	}
	settings := hookTestSettings("air/long-session/XL")
	settings.AnalysisSettings = AnalysisSettings{ReportType: DegradationEvent, AnalysisKind: StepAnalysis, Step: StepSettings{Relative: 25, Absolute: 30, Noise: 5}}
	data := make(chan QueryResultWithSettings, 1)
	data <- QueryResultWithSettings{queryResult: result, Settings: settings}
	close(data)

	SendDegradationsToHooks(MergeDegradations(InferDegradations(data)), server.Client(), []Hook{hookTestHook("TEST_STEP_HOOK_URL")})

	require.Equal(t, 1, stub.count())
	var event HookEvent
	require.NoError(t, json.Unmarshal(stub.bodies[0], &event))
	assert.Equal(t, "2010", event.Build, "the first slow night")
	assert.Equal(t, "2009", event.PreviousBuild, "the last fast night")
	assert.Equal(t, "step", event.Analysis)
	assert.Contains(t, event.Reason, "x20")
}

func TestTheDegradationsOfOneBuildReachTheHookAsOneEvent(t *testing.T) {
	server, stub := newHookStub(t, 0, 0)
	t.Setenv("TEST_BUILD_HOOK_URL", server.URL)
	t.Setenv("TEST_BUILD_HOOK_URL_TOKEN", "secret")

	degradation := func(build string, previous, current float64) Degradation {
		d := hookTestDegradation()
		d.Build = build
		d.medianValues = CenterValues{previousValue: previous, newValue: current}
		return d
	}
	lag := hookTestSettings("air/long-session/XXL")
	lag.Metric = "answer.XXL.streamLagP95Ms"
	settled := hookTestSettings("air/long-session/XXL")
	settled.Metric = "answer.XXL.streamEndToSettledMs"
	degradations := make(chan DegradationWithSettings, 3)
	degradations <- DegradationWithSettings{Details: degradation("1147869965", 100, 150), Settings: lag}
	degradations <- DegradationWithSettings{Details: degradation("1147869965", 574, 8570), Settings: settled}
	degradations <- DegradationWithSettings{Details: degradation("1147000000", 100, 200), Settings: lag}
	close(degradations)

	SendDegradationsToHooks(degradations, server.Client(), []Hook{hookTestHook("TEST_BUILD_HOOK_URL")})

	require.Equal(t, 2, stub.count(), "one event for each build")
	events := map[string]HookEvent{}
	for _, body := range stub.bodies {
		var event HookEvent
		require.NoError(t, json.Unmarshal(body, &event))
		events[event.Build] = event
	}
	night := events["1147869965"]
	assert.True(t, strings.HasPrefix(night.EventID, "test:1147869965:"), night.EventID)
	assert.NotEqual(t, night.EventID, events["1147000000"].EventID)
	assert.Equal(t, "answer.XXL.streamEndToSettledMs", night.Metric, "the largest change gives the fields of the event")
	require.Len(t, night.Degradations, 2)
	assert.Equal(t, "answer.XXL.streamEndToSettledMs", night.Degradations[0].Metric)
	assert.Equal(t, "answer.XXL.streamLagP95Ms", night.Degradations[1].Metric)
	assert.Len(t, events["1147000000"].Degradations, 1)
}

func TestTheEventIdOfABuildFollowsItsDegradations(t *testing.T) {
	t.Parallel()
	event := func(metric string) HookEvent {
		return HookEvent{Build: "1147869965", Project: "air/long-session/XXL", Metric: metric, ChangePercent: 10}
	}
	first := buildEvent("air-perf", []HookEvent{event("a"), event("b")})
	again := buildEvent("air-perf", []HookEvent{event("b"), event("a")})
	later := buildEvent("air-perf", []HookEvent{event("c")})
	assert.Equal(t, first.EventID, again.EventID, "a repeated delivery of the same degradations keeps its id")
	assert.NotEqual(t, first.EventID, later.EventID, "a later run with other degradations of the build gets a new id")
	assert.True(t, strings.HasPrefix(later.EventID, "air-perf:1147869965:"), later.EventID)
}
