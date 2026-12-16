package degradation_detector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ObservationConfig is where the detector reports the observations of quality incidents: Detective's
// PUT /api/v1/sources/ijperf/observations/{id} (Quality-Incidents-MVP.openapi.yaml) with a producer token.
type ObservationConfig struct {
	URL      string
	Token    string
	Instance string
	CI       string
}

// ObservationConfigFromEnv reads DETECTIVE_INCIDENTS_URL and DETECTIVE_INCIDENTS_PRODUCER_TOKEN, with INCIDENT_INSTANCE
// (default "ijperf") naming this IJ Perf and INCIDENT_CI_ID (default "teamcity") its CI. Without URL or token: off.
func ObservationConfigFromEnv() (ObservationConfig, bool) {
	config := ObservationConfig{
		URL:      strings.TrimRight(strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_URL")), "/"),
		Token:    strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN")),
		Instance: envOrDefault("INCIDENT_INSTANCE", "ijperf"),
		CI:       envOrDefault("INCIDENT_CI_ID", "teamcity"),
	}
	return config, config.URL != "" && config.Token != ""
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

const teamCityURL = "https://buildserver.labs.intellij.net"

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

type observationSeries struct {
	Instance  string `json:"instance"`
	DB        string `json:"db"`
	Table     string `json:"table"`
	Project   string `json:"project"`
	Metric    string `json:"metric"`
	Branch    string `json:"branch"`
	Machine   string `json:"machine"`
	Mode      string `json:"mode"`
	BuildType string `json:"buildType"`
	Unit      string `json:"unit"`
	Better    string `json:"better"`
	Statistic string `json:"statistic"`
}

type observationRun struct {
	CI          string `json:"ci"`
	BuildID     string `json:"buildId"`
	RunKey      string `json:"runKey"`
	BuildNumber string `json:"buildNumber,omitempty"`
	ObservedAt  string `json:"observedAt"`
	URL         string `json:"url,omitempty"`
}

type observationEstimate struct {
	Value float64 `json:"value"`
	N     int     `json:"n"`
}

type observationPoint struct {
	Series observationSeries `json:"series"`
	Run    observationRun    `json:"run"`
}

// Observation is the contract's Observation of a detected change, immutable once Detective stored it.
type Observation struct {
	SchemaVersion   int                  `json:"schemaVersion"`
	ObservationID   string               `json:"observationId"`
	Source          string               `json:"source"`
	Point           observationPoint     `json:"point"`
	Kind            string               `json:"kind"`
	Boundary        string               `json:"boundary"`
	Before          *observationEstimate `json:"before,omitempty"`
	After           observationEstimate  `json:"after"`
	PreviousRun     *observationRun      `json:"previousRun,omitempty"`
	Method          string               `json:"method"`
	DetectorVersion string               `json:"detectorVersion"`
	ChartURL        string               `json:"chartUrl"`
}

const detectorVersion = "1"

// observationOf is the observation of d, or false when d is not one of a performance series or its run is unknown.
// The id depends on the series and the run only, so a later run of the detector names the same observation.
func observationOf(d DegradationWithSettings, config ObservationConfig) (Observation, bool) {
	s, ok := d.Settings.(PerformanceSettings)
	run := d.Details.run
	if !ok || run == nil {
		return Observation{}, false
	}
	mode := s.Mode
	if mode == "" {
		mode = "default"
	}
	series := observationSeries{
		Instance: config.Instance, DB: s.Db, Table: s.Table, Project: s.Project, Metric: s.Metric, Branch: s.Branch,
		Machine: s.Machine, Mode: mode, BuildType: run.buildType, Unit: "ms", Better: better(s), Statistic: "median",
	}
	kind := "IMPROVEMENT"
	if d.Details.IsDegradation {
		kind = "REGRESSION"
	}
	buildNumber := ""
	if s.Db == "perfint" {
		buildNumber = d.Details.Build
	}
	o := Observation{
		SchemaVersion:   1,
		ObservationID:   observationID(series, run.buildID),
		Source:          "DETECTOR",
		Point:           observationPoint{Series: series, Run: runOf(config.CI, run.buildID, buildNumber, run.observedAt)},
		Kind:            kind,
		Boundary:        "UNKNOWN",
		After:           observationEstimate{Value: d.Details.medianValues.newValue, N: max(run.after, 1)},
		Method:          methodOf(d.Details),
		DetectorVersion: detectorVersion,
		ChartURL:        s.ChartURL(d.Details),
	}
	if run.previous != nil && run.before > 0 {
		previousNumber := ""
		if s.Db == "perfint" {
			previousNumber = run.previous.buildNumber
		}
		previous := runOf(config.CI, run.previous.buildID, previousNumber, run.previous.observedAt)
		o.Boundary = "EXACT"
		o.PreviousRun = &previous
		o.Before = &observationEstimate{Value: d.Details.medianValues.previousValue, N: run.before}
	}
	return o, true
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

func runOf(ci, buildID, buildNumber string, observedAt int64) observationRun {
	return observationRun{
		CI: ci, BuildID: buildID, RunKey: buildID, BuildNumber: buildNumber,
		ObservedAt: time.UnixMilli(observedAt).UTC().Format(time.RFC3339),
		URL:        teamCityURL + "/viewLog.html?buildId=" + buildID,
	}
}

func observationID(s observationSeries, buildID string) string {
	key := strings.Join([]string{s.Instance, s.DB, s.Table, s.Project, s.Metric, s.Branch, s.Machine, s.Mode, buildID}, "\x00")
	sum := sha256.Sum256([]byte(key))
	return "ijperf-" + hex.EncodeToString(sum[:12])
}

// PublishObservations reports each degradation to Detective as an observation, at most 5 at a time. A failure is
// logged and never stops the detector: the accident and the Slack message do not depend on it.
func PublishObservations(degradations <-chan DegradationWithSettings, client *http.Client, config ObservationConfig) {
	var wg sync.WaitGroup
	limit := make(chan struct{}, 5)
	for d := range degradations {
		observation, ok := observationOf(d, config)
		if !ok {
			continue
		}
		limit <- struct{}{}
		wg.Go(func() {
			defer func() { <-limit }()
			if err := putObservation(client, config, observation); err != nil {
				slog.Error("failed to report the observation to Detective", "error", err, "observation", observation.ObservationID)
			}
		})
	}
	wg.Wait()
}

func putObservation(client *http.Client, config ObservationConfig, o Observation) error {
	body, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	url := config.URL + "/api/v1/sources/ijperf/observations/" + o.ObservationID
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+config.Token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send: %w", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(answer)))
	}
	slog.Info("observation reported to Detective", "observation", o.ObservationID, "answer", strings.TrimSpace(string(answer)))
	return nil
}
