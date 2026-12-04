package main

import (
	"cmp"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	detector "github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector/setting"
)

// standingReport is a report about a state that stays for days, such as the tests without a subscriber. The same
// message every day teaches to skip the health channel, so the full report is sent on Mondays and the changes of
// the state on the other days.
type standingReport struct {
	// full describes the current state, empty when there is nothing to report.
	full    string
	details []string
	// changes describes the difference from the state of the previous run, empty when the states are equal.
	changes string
}

// messages returns the message of the run with the replies in its thread, an empty message when the run sends nothing.
// Without the state of the previous run the changes are not known, so the run sends the full report.
func (r standingReport) messages(previousKnown bool, day time.Weekday) (string, []string) {
	if !previousKnown {
		return r.full, r.details
	}
	if day != time.Monday || r.full == "" {
		return r.changes, nil
	}
	if r.changes == "" {
		return r.full, r.details
	}
	return r.full, append([]string{r.changes}, r.details...)
}

const (
	unitTestsWithoutSubscriberReport = "unit-tests-without-subscriber"
	unreachableSlackChannelsReport   = "unreachable-slack-channels"
)

// sendStandingReport sends what the report gives for the previous state and stores the current state for the next
// run. build gets the previous state, the zero value when it is not known.
func sendStandingReport[S any](client *http.Client, backendUrl string, name string, current S, build func(previous S) standingReport) {
	if os.Getenv("HEALTH_SLACK_CHANNEL") == "" {
		// A run without the health channel, such as a local one, must not move the state that the reports compare with.
		return
	}
	var previous S
	previousKnown, err := detector.FetchReportState(backendUrl, client, name, &previous)
	if err != nil {
		slog.Error("failed to load the previous state of the report, the full report is sent", "report", name, "error", err)
		var unknown S
		previous = unknown
	}
	text, details := build(previous).messages(previousKnown, time.Now().UTC().Weekday())
	if text != "" {
		if err := sendHealthThread(client, text, details); err != nil {
			// The state is not stored, so the next run reports the same changes.
			slog.Error("failed to send health message to slack", "error", err, "report", name)
			return
		}
	}
	if err := detector.SaveReportState(backendUrl, client, name, current); err != nil {
		slog.Error("failed to store the state of the report, the next run reports its changes again", "report", name, "error", err)
	}
}

// diffSorted returns the items that only current has and the items that only previous has, both sorted.
func diffSorted(previous, current []string) ([]string, []string) {
	var added, removed []string
	for _, item := range current {
		if !slices.Contains(previous, item) {
			added = append(added, item)
		}
	}
	for _, item := range previous {
		if !slices.Contains(current, item) {
			removed = append(removed, item)
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	return added, removed
}

// testsByOwner is the stored state of the report about the unit tests without a subscriber.
func testsByOwner(groups []setting.UnitTestsWithoutSubscriber) map[string][]string {
	result := make(map[string][]string, len(groups))
	for _, group := range groups {
		result[group.Owner] = group.Tests
	}
	return result
}

func countTests(byOwner map[string][]string) int {
	total := 0
	for _, tests := range byOwner {
		total += len(tests)
	}
	return total
}

// maxChangedPackages keeps a line of the changes short when the tests of an owner are in many packages.
const maxChangedPackages = 5

// unitTestsWithoutSubscriberChanges tells which tests started and which stopped going to the fallback channel
// since the previous run, empty when the tests are the same.
func unitTestsWithoutSubscriberChanges(previous, current map[string][]string, fallback string) string {
	added, removed := map[string][]string{}, map[string][]string{}
	for owner := range mergeKeys(previous, current) {
		a, r := diffSorted(previous[owner], current[owner])
		if len(a) > 0 {
			added[owner] = a
		}
		if len(r) > 0 {
			removed[owner] = r
		}
	}
	if len(added) == 0 && len(removed) == 0 {
		return ""
	}
	var text strings.Builder
	fmt.Fprintf(&text, ":information_source: The performance unit tests without a subscriber, whose alerts go to the fallback channel %s, changed: %d → %d.",
		fallback, countTests(previous), countTests(current))
	if len(added) > 0 {
		text.WriteString("\nNew:")
		writeChangedTests(&text, added)
	}
	if len(removed) > 0 {
		text.WriteString("\nNo longer there, because they got a subscriber, changed the owner or stopped running:")
		writeChangedTests(&text, removed)
	}
	return text.String()
}

func mergeKeys(a, b map[string][]string) map[string]bool {
	keys := map[string]bool{}
	for key := range a {
		keys[key] = true
	}
	for key := range b {
		keys[key] = true
	}
	return keys
}

// writeChangedTests writes one line for each owner, the owners with the most tests first.
func writeChangedTests(text *strings.Builder, byOwner map[string][]string) {
	owners := slices.SortedFunc(maps.Keys(byOwner), func(a, b string) int {
		return cmp.Or(cmp.Compare(len(byOwner[b]), len(byOwner[a])), cmp.Compare(a, b))
	})
	for _, owner := range owners {
		counts := map[string]int{}
		for _, test := range byOwner[owner] {
			counts[testPackage(test)]++
		}
		packages := sortedByCount(counts)
		parts := make([]string, 0, maxChangedPackages+1)
		for i, name := range packages {
			if i == maxChangedPackages {
				parts = append(parts, fmt.Sprintf("and %d more packages", len(packages)-maxChangedPackages))
				break
			}
			parts = append(parts, "`"+name+"` ("+strconv.Itoa(counts[name])+")")
		}
		fmt.Fprintf(text, "\n• %s: %d in %s", ownerLabel(owner), len(byOwner[owner]), strings.Join(parts, ", "))
	}
}

// sortedByCount returns the keys, the largest count first.
func sortedByCount(counts map[string]int) []string {
	return slices.SortedFunc(maps.Keys(counts), func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b))
	})
}

// unreachableSlackChannelsChanges tells which channels started and which stopped being reported since the previous
// run, empty when the channels are the same.
func unreachableSlackChannelsChanges(previous, current []string, privateKnown bool) string {
	added, removed := diffSorted(previous, current)
	if len(added) == 0 && len(removed) == 0 {
		return ""
	}
	var text strings.Builder
	fmt.Fprintf(&text, ":information_source: The Slack channels of the alerts that the bot cannot post to changed: %d → %d.", len(previous), len(current))
	if len(added) > 0 {
		fmt.Fprintf(&text, "\nNew: `#%s`\nSuch a channel is %s.", strings.Join(added, "`, `#"), unreachableSlackChannelCause(privateKnown))
	}
	if len(removed) > 0 {
		fmt.Fprintf(&text, "\nNo longer there, because the bot can post to them now or they left the settings: `#%s`", strings.Join(removed, "`, `#"))
	}
	return text.String()
}
