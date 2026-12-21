package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/util"

	detector "github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector/alerts"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector/setting"
)

func main() {
	backendUrl := getBackendUrl()
	client := createHttpClient(backendUrl, strings.TrimSpace(os.Getenv("BACKEND_TOKEN")))
	slog.Info("started")
	config := loadAlertsConfig(client)
	fallback := setting.FallbackChannel(config)
	detector.SetSlackFallbackChannel(fallback)
	analysisSettings := collectSettings(config, backendUrl, client)
	metrics := detector.FetchMetricsFromClickhouse(analysisSettings, client, backendUrl)
	metricsForDegradation := make(chan detector.QueryResultWithSettings, 5)
	metricsForMissingMetrics := make(chan detector.QueryResultWithSettings, 5)
	util.Broadcast(metrics, metricsForDegradation, metricsForMissingMetrics)

	var wg sync.WaitGroup

	wg.Go(func() {
		degradations := detector.InferDegradations(metricsForDegradation)
		insertionResults := detector.PostDegradations(client, backendUrl, degradations)
		filteredResults := detector.FilterErrors(insertionResults)
		mergedResults := detector.MergeDegradations(filteredResults)
		forSlack := make(chan detector.DegradationWithSettings, 100)
		forHooks := make(chan detector.DegradationWithSettings, 100)
		util.Broadcast(mergedResults, forSlack, forHooks)
		var send sync.WaitGroup
		send.Go(func() { detector.SendDegradationsToSlack(forSlack, client) })
		send.Go(func() { detector.SendDegradationsToHooks(forHooks, client, setting.Hooks()) })
		send.Wait()
	})

	wg.Go(func() {
		missingData := detector.InferMissingData(metricsForMissingMetrics)
		missingData = detector.PostMissingData(client, backendUrl, missingData)
		mergedMissingData := detector.MergeMissingData(missingData)
		detector.SendMissingDataMessages(mergedMissingData, client)
	})

	wg.Wait()
	reportSlackFailures(client, detector.SlackFailures(), fallback)
	slog.Info("finished")
}

func getBackendUrl() string {
	backendUrl := os.Getenv("BACKEND_URL")
	if backendUrl == "" {
		backendUrl = "https://ij-perf-api.labs.jb.gg" // Default URL
		slog.Info("BACKEND_URL is not set, using default value: %s", "url", backendUrl)
	}
	return backendUrl
}

// createHttpClient returns the client of the whole run. backendToken is the token of a Space application that the
// backend accepts (AT-5867); with an empty one the requests carry no credential.
func createHttpClient(backendUrl string, backendToken string) *http.Client {
	var transport http.RoundTripper = &http.Transport{
		MaxIdleConns:        20,
		MaxIdleConnsPerHost: 10,
	}
	if backend, err := url.Parse(backendUrl); err == nil && backendToken != "" {
		transport = backendAuth{host: backend.Host, token: backendToken, next: transport}
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: transport}
}

// backendAuth sends the token to the backend and to no other host: the same client talks to Slack, GitHub and the
// degradation hooks, which have credentials of their own.
type backendAuth struct {
	host  string
	token string
	next  http.RoundTripper
}

func (t backendAuth) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host == t.host && request.Header.Get("Authorization") == "" {
		// a RoundTripper must not change the request it is given
		request = request.Clone(request.Context())
		request.Header.Set("Authorization", "Bearer "+t.token)
	}
	return t.next.RoundTrip(request)
}

// loadAlertsConfig reads who gets which notification from the latest release of ide-infrastructure-alerts.
// GitHub being down must not cancel the run, so on a failure the run uses the config that is built into the image.
func loadAlertsConfig(client *http.Client) *alerts.Config {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	config, err := alerts.Load(ctx, client)
	if config == nil {
		slog.Error("failed to load the alerts config", "error", err)
		reportHealth(client, ":rotating_light: degradation-analyzer did not run: it failed to load the alerts config: "+err.Error())
		os.Exit(1)
	}
	if err != nil {
		slog.Error("failed to load the latest alerts config, using the one built into the image", "error", err, "version", config.Version)
		reportHealth(client, ":warning: degradation-analyzer failed to load the latest settings from ide-infrastructure-alerts: "+err.Error()+"\n"+
			"This run uses the settings of release `"+config.Version+"` that are built into the image, so later changes of the settings have no effect.")
	}
	slog.Info("alerts config loaded", "version", config.Version, "commit", config.Commit)
	return config
}

func collectSettings(config *alerts.Config, backendUrl string, client *http.Client) []detector.Settings {
	analysisSettings := make([]detector.Settings, 0, 25000)
	empty := make([]string, 0)
	backend := setting.NewBackend(backendUrl, client)
	if err := setting.CheckUnitTestOwners(backend); err != nil {
		slog.Error("failed to load the owners of the unit tests", "error", err)
		reportHealth(client, ":warning: degradation-analyzer failed to load the owners of the unit tests: "+err.Error()+"\n"+
			"In this run the messages about a unit test can go to the fallback channel instead of the channel of its owner.")
	}
	for _, g := range setting.Generators(config, backend) {
		settings := g.Generate()
		slog.Info("settings generated", "generator", g.Name, "count", len(settings))
		if len(settings) == 0 {
			empty = append(empty, g.Name)
		}
		analysisSettings = append(analysisSettings, settings...)
	}
	if len(empty) > 0 {
		reportEmptyGenerators(client, empty)
	}
	reportUnitTestsWithoutSubscriber(client, backendUrl, config, backend)
	reportUnreachableSlackChannels(client, backendUrl, analysisSettings)
	return analysisSettings
}

// reportUnreachableSlackChannels tells which channels of the settings the bot cannot post to.
func reportUnreachableSlackChannels(client *http.Client, backendUrl string, settings []detector.Settings) {
	seen := map[string]bool{}
	var channels []string
	for _, s := range settings {
		if channel := s.SlackChannel(); !seen[channel] {
			seen[channel] = true
			channels = append(channels, channel)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	unreachable, privateKnown, err := detector.FindUnreachableSlackChannels(ctx, client, channels)
	if err != nil {
		slog.Error("failed to check the slack channels of the settings", "error", err)
		return
	}
	slog.Info("slack channels checked", "channels", len(channels), "unreachable", unreachable, "privateKnown", privateKnown)
	sendStandingReport(client, backendUrl, unreachableSlackChannelsReport, unreachable, func(previous []string) standingReport {
		return standingReport{
			full:    unreachableSlackChannelsMessage(unreachable, privateKnown),
			changes: unreachableSlackChannelsChanges(previous, unreachable, privateKnown),
		}
	})
}

// unreachableSlackChannelCause tells what is wrong with a reported channel. Without the private channels of the bot
// a private channel is reported even when the bot is in it.
func unreachableSlackChannelCause(privateKnown bool) string {
	if privateKnown {
		return "misspelled, archived, or private without the bot in it"
	}
	return "misspelled, archived or private; the bot cannot list its private channels without the `groups:read` scope, so a private channel with the bot in it is here too"
}

// unreachableSlackChannelsMessage is empty when the bot posts to every channel.
func unreachableSlackChannelsMessage(channels []string, privateKnown bool) string {
	if len(channels) == 0 {
		return ""
	}
	return fmt.Sprintf(":warning: The bot cannot post to %d Slack channels of the alerts: `#%s`\n"+
		"Such a channel is %s. Fix the channel in ide-infrastructure-alerts or invite the bot to it. "+
		"A message that Slack rejects for such a channel goes to the fallback channel and is reported at the end of the run.",
		len(channels), strings.Join(channels, "`, `#"), unreachableSlackChannelCause(privateKnown))
}

// reportSlackFailures tells which channels did not get their messages: the owner does not see an alert that went
// to the fallback channel, and nobody sees a lost one.
func reportSlackFailures(client *http.Client, failures []detector.SlackFailure, fallback string) {
	if len(failures) == 0 {
		return
	}
	reportHealth(client, slackFailuresMessage(failures, fallback))
}

func slackFailuresMessage(failures []detector.SlackFailure, fallback string) string {
	total, lost := 0, 0
	for _, failure := range failures {
		total += failure.Count
		lost += failure.Count - failure.Redirected
	}
	var text strings.Builder
	fmt.Fprintf(&text, ":rotating_light: degradation-analyzer failed to send %d Slack messages to their channels: ", total)
	switch {
	case lost == 0:
		fmt.Fprintf(&text, "they went to the fallback channel %s instead.", fallback)
	case lost == total:
		text.WriteString("these alerts are lost.")
	default:
		fmt.Fprintf(&text, "%d went to the fallback channel %s instead, and %d are lost.", total-lost, fallback, lost)
	}
	for _, failure := range failures {
		fmt.Fprintf(&text, "\n• `#%s`: %d, the last error is `%s`", failure.Channel, failure.Count, failure.Error)
		if failureLost := failure.Count - failure.Redirected; failureLost > 0 && lost != total {
			fmt.Fprintf(&text, ", %d lost", failureLost)
		}
	}
	text.WriteString("\nFor `channel_not_found` or `not_in_channel`, fix the channel in ide-infrastructure-alerts or invite the bot to the channel.")
	return text.String()
}

// maxReportedOwners keeps the health message short when many owners have no subscriber.
const maxReportedOwners = 30

// reportUnitTestsWithoutSubscriber tells which owners have performance unit tests that nobody subscribed to: the
// messages about those tests go to the fallback channel, where the owner does not see them.
func reportUnitTestsWithoutSubscriber(client *http.Client, backendUrl string, config *alerts.Config, backend setting.Backend) {
	groups, fallback, err := setting.FindUnitTestsWithoutSubscriber(config, backend)
	if err != nil {
		// The failed request is already reported: by the check of the owners or as a generator without settings.
		slog.Error("failed to find the unit tests without a subscriber", "error", err)
		return
	}
	slog.Info("unit tests without a subscriber", "owners", len(groups), "fallback", fallback)
	current := testsByOwner(groups)
	sendStandingReport(client, backendUrl, unitTestsWithoutSubscriberReport, current, func(previous map[string][]string) standingReport {
		return standingReport{
			full:    unitTestsWithoutSubscriberMessage(groups, fallback),
			details: unitTestsWithoutSubscriberReplies(groups),
			changes: unitTestsWithoutSubscriberChanges(previous, current, fallback),
		}
	})
}

func ownerLabel(owner string) string {
	if owner == "" {
		return "no owner"
	}
	return "`" + owner + "`"
}

// unitTestsWithoutSubscriberMessage is empty when every test has a subscriber.
func unitTestsWithoutSubscriberMessage(groups []setting.UnitTestsWithoutSubscriber, fallback string) string {
	if len(groups) == 0 {
		return ""
	}
	total := 0
	for _, group := range groups {
		total += len(group.Tests)
	}
	var text strings.Builder
	fmt.Fprintf(&text, ":warning: %d performance unit tests have no subscriber in ide-infrastructure-alerts, so their alerts go to the fallback channel %s instead of the owner:", total, fallback)
	for i, group := range groups {
		if i == maxReportedOwners {
			fmt.Fprintf(&text, "\n• and %d more owners", len(groups)-maxReportedOwners)
			break
		}
		fmt.Fprintf(&text, "\n• %s: %d", ownerLabel(group.Owner), len(group.Tests))
	}
	text.WriteString("\nThe packages of the tests are in the thread. " +
		"To route them, add an owner claim or a test name pattern to `subscribers/<team>/ij-perf.yaml`, or fix the owner of the tests.")
	return text.String()
}

// maxReportedPackages keeps a reply of the thread short when an owner has tests in many packages.
const maxReportedPackages = 100

// unitTestsWithoutSubscriberReplies returns one reply for each reported owner: the packages of its tests with the
// number of the tests, the largest first. A package is what a name pattern or an OWNERSHIP file has to cover.
func unitTestsWithoutSubscriberReplies(groups []setting.UnitTestsWithoutSubscriber) []string {
	replies := make([]string, 0, min(len(groups), maxReportedOwners))
	for _, group := range groups[:min(len(groups), maxReportedOwners)] {
		counts := map[string]int{}
		for _, test := range group.Tests {
			counts[testPackage(test)]++
		}
		packages := sortedByCount(counts)
		var text strings.Builder
		fmt.Fprintf(&text, "%s: %d", ownerLabel(group.Owner), len(group.Tests))
		for i, name := range packages {
			if i == maxReportedPackages {
				fmt.Fprintf(&text, "\n• and %d more packages", len(packages)-maxReportedPackages)
				break
			}
			fmt.Fprintf(&text, "\n• `%s`: %d", name, counts[name])
		}
		replies = append(replies, text.String())
	}
	return replies
}

// packageSegment starts with a lowercase letter, as in `codeInsight`: the class after the package starts with a capital.
var packageSegment = regexp.MustCompile(`^[a-z_][A-Za-z0-9_]*$`)

// testPackage returns the Java package of the test: the segments before the class. A name of another
// form, such as `kubernetes-goland-server/codeSearch`, is returned as is.
func testPackage(test string) string {
	segments := strings.Split(test, ".")
	end := 0
	for end < len(segments) && packageSegment.MatchString(segments[end]) {
		end++
	}
	if end == 0 || end == len(segments) {
		return test
	}
	return strings.Join(segments[:end], ".")
}

func reportEmptyGenerators(client *http.Client, names []string) {
	slog.Error("no settings generated, the corresponding subscribers get no degradation or missing-data alerts", "generators", names)
	reportHealth(client, ":rotating_light: degradation-analyzer generated no settings for: `"+strings.Join(names, "`, `")+"`\n"+
		"Those subscribers get no degradation and no missing-data alerts until this is fixed. "+
		"Check the CronJob logs and the subscriber's ij-perf.yaml in ide-infrastructure-alerts for a config or backend error.")
}

func reportHealth(client *http.Client, text string) {
	if err := sendHealthThread(client, text, nil); err != nil {
		slog.Error("failed to send health message to slack", "error", err)
	}
}

// sendHealthThread sends the message to the health channel and the details as replies to it.
func sendHealthThread(client *http.Client, text string, details []string) error {
	channel := os.Getenv("HEALTH_SLACK_CHANNEL")
	if channel == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return detector.SendSlackThread(ctx, client, detector.SlackMessage{Channel: channel, Text: text}, details)
}
