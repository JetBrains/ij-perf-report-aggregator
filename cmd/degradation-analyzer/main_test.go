package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/degradation-detector/setting"
	"github.com/stretchr/testify/assert"
)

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
