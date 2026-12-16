package incidents

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/machine"
)

// ObservePath registers the point a person picked on a chart as a MANUAL observation, so that it can open or join an
// incident: the contract stores observations only with a producer token, which the dashboard does not have.
const ObservePath = "/api/incidents/observe"

// PointPath answers the observation ObservePath would store, without storing it: the series of a chart point as
// Detective names it, for its markers.
const PointPath = "/api/incidents/point"

// pointRequest names the point of a chart: its series on the machine of the run, the build and the build before it.
// The values come from IJ Perf's measurements, not from the request.
type pointRequest struct {
	DB              string `json:"db"`
	Table           string `json:"table"`
	Project         string `json:"project"`
	Metric          string `json:"metric"`
	Branch          string `json:"branch"`
	Machine         string `json:"machine"`
	Mode            string `json:"mode"`
	Unit            string `json:"unit"`
	Better          string `json:"better"`
	BuildID         uint64 `json:"buildId"`
	PreviousBuildID uint64 `json:"previousBuildId,omitempty"`
	ChartURL        string `json:"chartUrl"`
}

func (p pointRequest) validate() error {
	for name, value := range map[string]string{
		"db": p.DB, "table": p.Table, "project": p.Project, "metric": p.Metric, "branch": p.Branch, "machine": p.Machine,
	} {
		if strings.TrimSpace(value) == "" {
			return errors.New(name + " is required")
		}
	}
	if p.BuildID == 0 {
		return errors.New("buildId is required")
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

func (p pointRequest) query() contract.PointQuery {
	ids := []uint64{p.BuildID}
	if p.PreviousBuildID != 0 {
		ids = append(ids, p.PreviousBuildID)
	}
	return contract.PointQuery{
		DB: p.DB, Table: p.Table, Project: p.Project, Metric: p.Metric, Branch: p.Branch, Machine: p.Machine, Mode: p.Mode,
		BuildIDs: ids,
	}
}

// manualObservation is the observation of the point's run and the run before it. Its id names the series and both
// runs, so a replay of the same point is the same signal. The machine becomes its hardware group, the lane of the
// recovery checks and the name the detector uses.
func manualObservation(p pointRequest, run contract.PointRun, previous *contract.PointRun, producer contract.Producer) contract.Observation {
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
		Machine: lane, Mode: mode, BuildType: run.BuildType, Unit: unit, Better: better, Statistic: "median",
	}
	buildID := strconv.FormatUint(run.BuildID, 10)
	chart := canonicalChartURL(p.ChartURL, series)
	key := append(series.SeriesKey(), buildID, chart)
	o := contract.Observation{
		SchemaVersion: 1,
		Source:        "MANUAL",
		Point:         contract.Point{Series: series, Run: contract.NewRun(producer.CI, buildID, run.BuildNumber, run.ObservedAt)},
		Kind:          "UNKNOWN",
		Boundary:      "UNKNOWN",
		After:         contract.Estimate{Value: run.Value, N: 1},
		ChartURL:      chart,
	}
	if previous != nil {
		previousID := strconv.FormatUint(previous.BuildID, 10)
		previousRun := contract.NewRun(producer.CI, previousID, previous.BuildNumber, previous.ObservedAt)
		o.Boundary = "EXACT"
		o.PreviousRun = &previousRun
		o.Before = &contract.Estimate{Value: previous.Value, N: 1}
		o.Kind = kindOf(previous.Value, run.Value, better)
		key = append(key, previousID)
	}
	o.ObservationID = contract.ObservationID("ijperf-manual-", key...)
	return o
}

// canonicalChartURL is the page of the point with only the series in its query, in a fixed order: the address a
// person opened carries the time range, the selected point and other view state, which must not make the same point
// another observation (Detective refuses a changed body under the same id).
func canonicalChartURL(raw string, s contract.Series) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	query := url.Values{}
	query.Set("project", s.Project)
	query.Set("measure", s.Metric)
	query.Set("machine", s.Machine)
	query.Set("branch", s.Branch)
	query.Set("mode", s.Mode)
	return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawQuery: query.Encode()}).String()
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
func ObserveHandler(config Config, producer contract.Producer, runs contract.RunLookup, identify Identify) http.Handler {
	return pointHandler(config, producer, runs, identify, func(w http.ResponseWriter, r *http.Request, person string, o contract.Observation) {
		receipt, err := producer.Put(r.Context(), o)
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
		writeJSON(w, receipt)
	})
}

// PointHandler answers the observation of the point of the request without storing it.
func PointHandler(config Config, producer contract.Producer, runs contract.RunLookup, identify Identify) http.Handler {
	return pointHandler(config, producer, runs, identify, func(w http.ResponseWriter, _ *http.Request, _ string, o contract.Observation) {
		writeJSON(w, o)
	})
}

func pointHandler(config Config, producer contract.Producer, runs contract.RunLookup, identify Identify,
	answer func(http.ResponseWriter, *http.Request, string, contract.Observation),
) http.Handler {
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
		point, ok := readPoint(w, r)
		if !ok {
			return
		}
		found, err := runs(r.Context(), point.query())
		if err != nil {
			slog.Warn("incidents: cannot read the point", "error", err)
			writeError(w, http.StatusBadRequest, "invalid", "cannot read the point: "+err.Error())
			return
		}
		run, ok := found[point.BuildID]
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "no run of build "+strconv.FormatUint(point.BuildID, 10)+" in this series")
			return
		}
		var previous *contract.PointRun
		if p, ok := found[point.PreviousBuildID]; ok && point.PreviousBuildID != 0 {
			previous = &p
		}
		answer(w, r, person, manualObservation(point, run, previous, producer))
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func readPoint(w http.ResponseWriter, r *http.Request) (pointRequest, bool) {
	var point pointRequest
	body, ok := readBody(w, r)
	if !ok {
		return point, false
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&point); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "body must be a chart point: "+err.Error())
		return point, false
	}
	if err := point.validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return point, false
	}
	return point, true
}
