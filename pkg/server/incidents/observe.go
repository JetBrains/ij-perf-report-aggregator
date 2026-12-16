package incidents

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/machine"
)

// ObservePath registers the point a person picked on a chart as a MANUAL observation, so that it can open or join an
// incident: the contract stores observations only with a producer token, which the dashboard does not have.
const ObservePath = "/api/incidents/observe"

type pointRun struct {
	BuildID    uint64  `json:"buildId"`
	ObservedAt int64   `json:"observedAt"`
	Value      float64 `json:"value"`
}

// pointRequest is the point of a chart: its series, its run and the run before it.
type pointRequest struct {
	DB        string    `json:"db"`
	Table     string    `json:"table"`
	Project   string    `json:"project"`
	Metric    string    `json:"metric"`
	Branch    string    `json:"branch"`
	Machine   string    `json:"machine"`
	Mode      string    `json:"mode"`
	BuildType string    `json:"buildType"`
	Unit      string    `json:"unit"`
	Better    string    `json:"better"`
	Run       pointRun  `json:"run"`
	Previous  *pointRun `json:"previous,omitempty"`
	ChartURL  string    `json:"chartUrl"`
}

func (p pointRequest) validate() error {
	for name, value := range map[string]string{
		"db": p.DB, "table": p.Table, "project": p.Project, "metric": p.Metric, "branch": p.Branch, "machine": p.Machine,
		"buildType": p.BuildType,
	} {
		if strings.TrimSpace(value) == "" {
			return errors.New(name + " is required")
		}
	}
	if p.Run.BuildID == 0 || p.Run.ObservedAt <= 0 {
		return errors.New("run needs a buildId and observedAt")
	}
	if p.Previous != nil && (p.Previous.BuildID == 0 || p.Previous.ObservedAt <= 0) {
		return errors.New("previous needs a buildId and observedAt")
	}
	if !strings.HasPrefix(p.ChartURL, "http://") && !strings.HasPrefix(p.ChartURL, "https://") {
		return errors.New("chartUrl must be an http(s) URL")
	}
	switch p.Better {
	case "", "LOWER", "HIGHER", "UNKNOWN":
	default:
		return errors.New("better must be LOWER, HIGHER or UNKNOWN")
	}
	return nil
}

// manualObservation is the observation of p. Its id names the series, both runs and their values, so a replay of the
// same point is the same signal. The machine becomes its hardware group, the lane the recovery checks read.
func manualObservation(p pointRequest, producer contract.Producer) contract.Observation {
	mode := p.Mode
	if mode == "" {
		mode = "default"
	}
	lane := p.Machine
	if group := machine.GroupName(p.Machine); group != "" && group != "Unknown" {
		lane = group
	}
	better := p.Better
	if better == "" {
		better = "LOWER"
	}
	unit := p.Unit
	if unit == "" {
		unit = "ms"
	}
	series := contract.Series{
		Instance: producer.Instance, DB: p.DB, Table: p.Table, Project: p.Project, Metric: p.Metric, Branch: p.Branch,
		Machine: lane, Mode: mode, BuildType: p.BuildType, Unit: unit, Better: better, Statistic: "median",
	}
	buildID := strconv.FormatUint(p.Run.BuildID, 10)
	key := append(series.SeriesKey(), buildID, strconv.FormatFloat(p.Run.Value, 'g', -1, 64))
	o := contract.Observation{
		SchemaVersion: 1,
		Source:        "MANUAL",
		Point:         contract.Point{Series: series, Run: contract.NewRun(producer.CI, buildID, "", time.UnixMilli(p.Run.ObservedAt))},
		Kind:          "UNKNOWN",
		Boundary:      "UNKNOWN",
		After:         contract.Estimate{Value: p.Run.Value, N: 1},
		ChartURL:      p.ChartURL,
	}
	if previous := p.Previous; previous != nil {
		previousID := strconv.FormatUint(previous.BuildID, 10)
		run := contract.NewRun(producer.CI, previousID, "", time.UnixMilli(previous.ObservedAt))
		o.Boundary = "EXACT"
		o.PreviousRun = &run
		o.Before = &contract.Estimate{Value: previous.Value, N: 1}
		o.Kind = kindOf(previous.Value, p.Run.Value, better)
		key = append(key, previousID, strconv.FormatFloat(previous.Value, 'g', -1, 64))
	}
	o.ObservationID = contract.ObservationID("ijperf-manual-", key...)
	return o
}

func kindOf(before, after float64, better string) string {
	switch {
	case after == before || better == "UNKNOWN":
		return "NEUTRAL"
	case (after > before) == (better == "LOWER"):
		return "REGRESSION"
	default:
		return "IMPROVEMENT"
	}
}

// ObserveHandler stores the point of the request as a MANUAL observation and answers Detective's receipt.
func ObserveHandler(config Config, producer contract.Producer, identify Identify) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, http.StatusMethodNotAllowed, "invalid", "use POST")
			return
		}
		person, ok := personOf(w, r, config, identify)
		if !ok {
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		var point pointRequest
		decoder := json.NewDecoder(strings.NewReader(string(body)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&point); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "body must be a chart point: "+err.Error())
			return
		}
		if err := point.validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
		observation := manualObservation(point, producer)
		receipt, err := producer.Put(r.Context(), observation)
		if statusError, isStatus := errors.AsType[*contract.StatusError](err); isStatus {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusError.Status)
			_, _ = w.Write(statusError.Body)
			return
		}
		if err != nil {
			slog.Warn("incidents: cannot store the observation", "error", err, "person", person)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Detective is unavailable")
			return
		}
		slog.Info("incidents: point observed", "person", person, "observation", receipt.ObservationID, "signal", receipt.SignalID)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(receipt)
	})
}
