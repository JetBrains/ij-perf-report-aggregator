package degradation_detector

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
)

// runContext locates the run of a degradation in the analysed series: its TeamCity build and the run before it.
type runContext struct {
	buildID    string
	buildType  string
	observedAt int64
	previous   *previousRun
	// before and after count the analysed runs before the run and from it on.
	before int
	after  int
}

type previousRun struct {
	buildID     string
	buildNumber string
	observedAt  int64
}

// locateRun finds the run of d in data by its build and time; nil when the series does not have it.
func locateRun(data queryResult, d Degradation) *runContext {
	n := len(data.timestamps)
	if len(data.builds) != n || len(data.buildTypes) != n || len(data.buildIDs) != n {
		return nil
	}
	index := -1
	for i := n - 1; i >= 0; i-- {
		if data.timestamps[i] == d.timestamp && data.builds[i] == d.Build {
			index = i
			break
		}
	}
	if index < 0 {
		return nil
	}
	run := &runContext{
		buildID:    data.buildIDs[index],
		buildType:  data.buildTypes[index],
		observedAt: data.timestamps[index],
		before:     index,
		after:      n - index,
	}
	if index > 0 {
		run.previous = &previousRun{buildID: data.buildIDs[index-1], buildNumber: data.builds[index-1], observedAt: data.timestamps[index-1]}
	}
	return run
}

const detectorVersion = "1"

// observationOf is the observation of d, or false when d is not one of a performance series or its run is unknown.
// The id depends on the series and the run only, so a later run of the detector names the same observation.
func observationOf(d DegradationWithSettings, producer incidents.Producer) (incidents.Observation, bool) {
	s, ok := d.Settings.(PerformanceSettings)
	run := d.Details.run
	if !ok || run == nil {
		return incidents.Observation{}, false
	}
	mode := s.Mode
	if mode == "" {
		mode = "default"
	}
	series := incidents.Series{
		Instance: producer.Instance, DB: s.Db, Table: s.Table, Project: s.Project, Metric: s.Metric, Branch: s.Branch,
		Machine: laneOf(s.Machine), Mode: mode, BuildType: run.buildType, Unit: "ms", Better: better(s), Statistic: "median",
	}
	kind := "IMPROVEMENT"
	if d.Details.IsDegradation {
		kind = "REGRESSION"
	}
	buildNumber := func(number string) string {
		if s.Db == "perfint" {
			return number
		}
		return ""
	}
	o := incidents.Observation{
		SchemaVersion: 1,
		ObservationID: incidents.ObservationID("ijperf-", append(series.SeriesKey(), run.buildID)...),
		Source:        "DETECTOR",
		Point: incidents.Point{
			Series: series,
			Run:    incidents.NewRun(producer.CI, run.buildID, buildNumber(d.Details.Build), time.UnixMilli(run.observedAt)),
		},
		Kind:            kind,
		Boundary:        "UNKNOWN",
		After:           incidents.Estimate{Value: d.Details.medianValues.newValue, N: max(run.after, 1)},
		Method:          methodOf(d.Details),
		DetectorVersion: detectorVersion,
		ChartURL:        s.ChartURL(d.Details),
	}
	if run.previous != nil && run.before > 0 {
		previous := incidents.NewRun(producer.CI, run.previous.buildID, buildNumber(run.previous.buildNumber), time.UnixMilli(run.previous.observedAt))
		o.Boundary = "EXACT"
		o.PreviousRun = &previous
		o.Before = &incidents.Estimate{Value: d.Details.medianValues.previousValue, N: run.before}
	}
	return o, true
}

// laneOf is the hardware group of a machine pattern, the name a chart point and getMeasurements use for the lane, or
// the pattern itself when it has no group.
func laneOf(pattern string) string {
	if group := getMachineGroup(pattern); group != "" {
		return group
	}
	return pattern
}

// better is the direction of improvement: the analyses report a higher value as a degradation, except a threshold
// analysis that alerts below its threshold.
func better(s PerformanceSettings) string {
	if s.GetAnalysisKind() == ThresholdAnalysis && s.GetThresholdMode() == ThresholdLessThan {
		return "HIGHER"
	}
	return "LOWER"
}

func methodOf(d Degradation) string {
	switch {
	case d.step != nil:
		return "step"
	case d.threshold != nil:
		return "threshold"
	default:
		return "change-point"
	}
}

// PublishObservations reports each degradation to Detective as an observation, at most 5 at a time. A failure is
// logged and never stops the detector: the accident and the Slack message do not depend on it.
func PublishObservations(degradations <-chan DegradationWithSettings, producer incidents.Producer) {
	var wg sync.WaitGroup
	limit := make(chan struct{}, 5)
	for d := range degradations {
		observation, ok := observationOf(d, producer)
		if !ok {
			continue
		}
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			receipt, err := producer.Put(ctx, observation)
			if err != nil {
				slog.Error("failed to report the observation to Detective", "error", err, "observation", observation.ObservationID)
				return
			}
			slog.Info("observation reported to Detective", "observation", receipt.ObservationID, "signal", receipt.SignalID)
		})
	}
	wg.Wait()
}
