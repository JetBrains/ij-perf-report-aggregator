package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestStandingReportMessages(t *testing.T) {
	t.Parallel()
	changed := standingReport{full: "full", details: []string{"details"}, changes: "changes"}
	same := standingReport{full: "full", details: []string{"details"}}
	fixed := standingReport{changes: "changes"}

	tests := []struct {
		name          string
		report        standingReport
		previousKnown bool
		day           time.Weekday
		text          string
		details       []string
	}{
		{"the first run sends the full report", changed, false, time.Wednesday, "full", []string{"details"}},
		{"the first run with nothing to report", standingReport{}, false, time.Monday, "", nil},
		{"a weekday sends the changes", changed, true, time.Wednesday, "changes", nil},
		{"a weekday without changes sends nothing", same, true, time.Sunday, "", nil},
		{"Monday sends the full report", same, true, time.Monday, "full", []string{"details"}},
		{"Monday puts the changes first in the thread", changed, true, time.Monday, "full", []string{"changes", "details"}},
		{"Monday with everything fixed sends the changes", fixed, true, time.Monday, "changes", nil},
		{"Monday with nothing to report", standingReport{}, true, time.Monday, "", nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			text, details := test.report.messages(test.previousKnown, test.day)
			assert.Equal(t, test.text, text)
			assert.Equal(t, test.details, details)
		})
	}
	assert.Equal(t, []string{"details"}, changed.details, "the details of the report are not changed")
}

func TestUnitTestsWithoutSubscriberChanges(t *testing.T) {
	t.Parallel()
	previous := map[string][]string{
		"IJPL NLP": {"com.grazie.ATest.a", "com.grazie.BTest.b", "org.markdown.CTest.c"},
		"Rider":    {"com.lua.ATest.a"},
		"":         {"sshj.exec_warm"},
	}
	current := map[string][]string{
		"Rider": {"com.lua.ATest.a", "com.lua.BTest.b"},
		"IJPL":  {"com.vfs.ATest.a"},
		"":      {"sshj.exec_warm"},
	}

	assert.Equal(t, ":information_source: The performance unit tests without a subscriber, whose alerts go to the fallback channel #fallback, changed: 5 → 4.\n"+
		"New:\n"+
		"• `IJPL`: 1 in `com.vfs` (1)\n"+
		"• `Rider`: 1 in `com.lua` (1)\n"+
		"No longer there, because they got a subscriber, changed the owner or stopped running:\n"+
		"• `IJPL NLP`: 3 in `com.grazie` (2), `org.markdown` (1)", unitTestsWithoutSubscriberChanges(previous, current, "#fallback"))

	assert.Empty(t, unitTestsWithoutSubscriberChanges(current, current, "#fallback"))
	assert.Contains(t, unitTestsWithoutSubscriberChanges(nil, current, "#fallback"), "changed: 0 → 4.\nNew:\n")
	assert.Contains(t, unitTestsWithoutSubscriberChanges(current, nil, "#fallback"), "changed: 4 → 0.\nNo longer there")
}

func TestUnitTestsWithoutSubscriberChangesLimitPackages(t *testing.T) {
	t.Parallel()
	current := map[string][]string{"Owner": {"a.T.t", "b.T.t", "c.T.t", "d.T.t", "e.T.t", "f.T.t", "g.T.t"}}

	assert.Contains(t, unitTestsWithoutSubscriberChanges(nil, current, "#fallback"),
		"• `Owner`: 7 in `a` (1), `b` (1), `c` (1), `d` (1), `e` (1), and 2 more packages")
}

func TestUnreachableSlackChannelsChanges(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ":information_source: The Slack channels of the alerts that the bot cannot post to changed: 2 → 2.\n"+
		"New: `#a-typo`\n"+
		"Such a channel is misspelled, archived, or private without the bot in it.\n"+
		"No longer there, because the bot can post to them now or they left the settings: `#fixed`",
		unreachableSlackChannelsChanges([]string{"fixed", "private-team"}, []string{"a-typo", "private-team"}, true))
	assert.Empty(t, unreachableSlackChannelsChanges([]string{"private-team"}, []string{"private-team"}, true))
	assert.Empty(t, unreachableSlackChannelsChanges(nil, nil, true))
}
