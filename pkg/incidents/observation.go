// Package incidents holds IJ Perf's side of the quality incidents contract with Detective
// (Quality-Incidents-MVP.openapi.yaml): the observations IJ Perf produces and the client that stores them.
package incidents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// TeamCityURL is the CI of the runs IJ Perf measures.
const TeamCityURL = "https://buildserver.labs.intellij.net"

type Series struct {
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

type Run struct {
	CI          string `json:"ci"`
	BuildID     string `json:"buildId"`
	RunKey      string `json:"runKey"`
	BuildNumber string `json:"buildNumber,omitempty"`
	ObservedAt  string `json:"observedAt"`
	URL         string `json:"url,omitempty"`
}

type Estimate struct {
	Value float64 `json:"value"`
	N     int     `json:"n"`
}

type Point struct {
	Series Series `json:"series"`
	Run    Run    `json:"run"`
}

// Observation is the contract's Observation, immutable once Detective stored it: a replay of the same body is
// accepted, another body under the same id is a 409.
type Observation struct {
	SchemaVersion   int       `json:"schemaVersion"`
	ObservationID   string    `json:"observationId"`
	Source          string    `json:"source"`
	Point           Point     `json:"point"`
	Kind            string    `json:"kind"`
	Boundary        string    `json:"boundary"`
	Before          *Estimate `json:"before,omitempty"`
	After           Estimate  `json:"after"`
	PreviousRun     *Run      `json:"previousRun,omitempty"`
	Method          string    `json:"method,omitempty"`
	DetectorVersion string    `json:"detectorVersion,omitempty"`
	ChartURL        string    `json:"chartUrl"`
}

// Receipt is Detective's answer to a stored observation.
type Receipt struct {
	ObservationID string `json:"observationId"`
	SignalID      string `json:"signalId"`
}

// NewRun is a TeamCity run of IJ Perf: one run per build and series, so the build id is also the run key.
func NewRun(ci, buildID, buildNumber string, observedAt time.Time) Run {
	return Run{
		CI: ci, BuildID: buildID, RunKey: buildID, BuildNumber: buildNumber,
		ObservedAt: observedAt.UTC().Format(time.RFC3339),
		URL:        TeamCityURL + "/viewLog.html?buildId=" + buildID,
	}
}

// ObservationID names an observation by its prefix and the parts that make it the same observation.
func ObservationID(prefix string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return prefix + hex.EncodeToString(sum[:12])
}

// SeriesKey lists the fields that identify a series, for ObservationID.
func (s Series) SeriesKey() []string {
	return []string{s.Instance, s.DB, s.Table, s.Project, s.Metric, s.Branch, s.Machine, s.Mode}
}

// Producer stores observations in Detective with a producer token.
type Producer struct {
	URL      string
	Token    string
	Instance string
	CI       string
	Client   *http.Client
}

// ProducerFromEnv reads DETECTIVE_INCIDENTS_URL and DETECTIVE_INCIDENTS_PRODUCER_TOKEN, with INCIDENT_INSTANCE (default
// "ijperf") naming this IJ Perf and INCIDENT_CI_ID (default "teamcity") its CI. Without URL or token: off.
func ProducerFromEnv() (Producer, bool) {
	p := Producer{
		URL:      strings.TrimRight(strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_URL")), "/"),
		Token:    strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_PRODUCER_TOKEN")),
		Instance: EnvOr("INCIDENT_INSTANCE", "ijperf"),
		CI:       EnvOr("INCIDENT_CI_ID", "teamcity"),
	}
	return p, p.URL != "" && p.Token != ""
}

// EnvOr is the trimmed value of key, or fallback when it is unset or blank.
func EnvOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// StatusError is a refusal of Detective, with its status and the contract's Error body.
type StatusError struct {
	Status int
	Body   []byte
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, strings.TrimSpace(string(e.Body)))
}

// Put stores o: PUT /api/v1/sources/ijperf/observations/{id}.
func (p Producer) Put(ctx context.Context, o Observation) (Receipt, error) {
	body, err := json.Marshal(o)
	if err != nil {
		return Receipt{}, fmt.Errorf("marshal: %w", err)
	}
	url := p.URL + "/api/v1/sources/ijperf/observations/" + o.ObservationID
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return Receipt{}, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Token)
	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Receipt{}, fmt.Errorf("send: %w", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return Receipt{}, &StatusError{Status: resp.StatusCode, Body: answer}
	}
	var receipt Receipt
	if err := json.Unmarshal(answer, &receipt); err != nil {
		return Receipt{}, fmt.Errorf("receipt: %w", err)
	}
	return receipt, nil
}

// PointQuery names the runs of a chart point: its series on one machine, and the builds to read.
type PointQuery struct {
	DB       string
	Table    string
	Project  string
	Metric   string
	Branch   string
	Machine  string
	Mode     string
	BuildIDs []uint64
}

// PointRun is a run of a chart point as IJ Perf stored it.
type PointRun struct {
	BuildID     uint64
	BuildNumber string
	BuildType   string
	ObservedAt  time.Time
	Value       float64
}

// RunLookup reads the runs of a point from IJ Perf's measurements, by build id.
type RunLookup func(ctx context.Context, q PointQuery) (map[uint64]PointRun, error)

// ChartLane is a line of a chart as IJ Perf stores it: the run fields that, with a metric, make a series.
type ChartLane struct {
	Project   string
	Branch    string
	Machine   string
	Mode      string
	BuildType string
}

// LaneLookup lists the lanes of projects in a table since a time.
type LaneLookup func(ctx context.Context, db, table string, projects []string, since time.Time) ([]ChartLane, error)

// Lookups are the reads of IJ Perf's measurements the incidents gateway needs.
type Lookups struct {
	Runs  RunLookup
	Lanes LaneLookup
}

// InvestigationUpdate is the state of an investigation IJ Perf runs for an incident: RUNNING, DONE or FAILED.
type InvestigationUpdate struct {
	State  string `json:"state"`
	URL    string `json:"url,omitempty"`
	Result string `json:"result,omitempty"`
}

// maxInvestigationResult is the contract's maximum of InvestigationUpdate.result.
const maxInvestigationResult = 4000

// UpdateInvestigation reports the state of investigation id: PUT /api/v1/sources/ijperf/investigations/{id}.
func (p Producer) UpdateInvestigation(ctx context.Context, id string, update InvestigationUpdate) error {
	if runes := []rune(update.Result); len(runes) > maxInvestigationResult {
		update.Result = string(runes[:maxInvestigationResult-1]) + "…"
	}
	body, err := json.Marshal(update)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	url := p.URL + "/api/v1/sources/ijperf/investigations/" + id
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Token)
	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send: %w", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return &StatusError{Status: resp.StatusCode, Body: answer}
	}
	return nil
}
