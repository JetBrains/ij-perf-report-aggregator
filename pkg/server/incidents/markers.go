package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/machine"
)

// MarkersPath answers the incident markers of a chart's projects and metrics: IJ Perf finds the lanes of the projects
// in ClickHouse, names their series as Detective does, and asks Detective's getMarkers for the person.
const MarkersPath = "/api/incidents/markers"

const (
	maxMarkerProjects = 200
	maxMarkerMetrics  = 50
	maxMarkerDays     = 400
	// the contract's maximum of MarkersQuery.series
	maxMarkerSeries = 1000
	maxMarkerPages  = 10
)

type markersRequest struct {
	DB       string   `json:"db"`
	Table    string   `json:"table"`
	Projects []string `json:"projects"`
	Metrics  []string `json:"metrics"`
	Days     int      `json:"days"`
}

func (r markersRequest) validate() error {
	switch {
	case strings.TrimSpace(r.DB) == "" || strings.TrimSpace(r.Table) == "":
		return errors.New("db and table are required")
	case len(r.Projects) == 0 || len(r.Projects) > maxMarkerProjects:
		return errors.New("projects must have 1 to 200 items")
	case len(r.Metrics) == 0 || len(r.Metrics) > maxMarkerMetrics:
		return errors.New("metrics must have 1 to 50 items")
	case r.Days < 1 || r.Days > maxMarkerDays:
		return errors.New("days must be between 1 and 400")
	}
	return nil
}

// chartMarker is a marker of Detective located on a chart line by project and metric.
type chartMarker struct {
	Project     string `json:"project"`
	Metric      string `json:"metric"`
	BuildID     string `json:"buildId"`
	BuildNumber string `json:"buildNumber,omitempty"`
	ObservedAt  string `json:"observedAt"`
	Key         string `json:"key"`
	Status      string `json:"status"`
	Health      string `json:"health"`
	Role        string `json:"role"`
	MarkerKind  string `json:"markerKind"`
	Severity    string `json:"severity,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
}

type detectiveMarker struct {
	SeriesIndex int          `json:"seriesIndex"`
	Run         contract.Run `json:"run"`
	Key         string       `json:"key"`
	Status      string       `json:"status"`
	Health      string       `json:"health"`
	Role        string       `json:"role"`
	MarkerKind  string       `json:"markerKind"`
	Severity    string       `json:"severity,omitempty"`
	Resolution  string       `json:"resolution,omitempty"`
}

type markersPage struct {
	Items      []detectiveMarker `json:"items"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

// chartSeries names the series of every lane and metric as observations do: the machine as its hardware group and
// the default mode as "default". Lanes that differ only by agent are one series.
func chartSeries(instance string, req markersRequest, lanes []contract.ChartLane) []contract.Series {
	seen := map[string]bool{}
	var series []contract.Series
	for _, lane := range lanes {
		group := lane.Machine
		if name := machine.GroupName(lane.Machine); name != "" && name != "Unknown" {
			group = name
		}
		mode := lane.Mode
		if mode == "" {
			mode = "default"
		}
		for _, metric := range req.Metrics {
			s := contract.Series{
				Instance: instance, DB: req.DB, Table: req.Table, Project: lane.Project, Metric: metric, Branch: lane.Branch,
				Machine: group, Mode: mode, BuildType: lane.BuildType, Unit: "ms", Better: "LOWER", Statistic: "median",
			}
			key := strings.Join(append(s.SeriesKey(), s.BuildType), "\x00")
			if seen[key] {
				continue
			}
			seen[key] = true
			series = append(series, s)
		}
	}
	return series
}

// MarkersHandler answers the chart markers of the request.
func MarkersHandler(config Config, producer contract.Producer, lanes contract.LaneLookup, identify Identify) http.Handler {
	config = config.withDefaults()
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
		var req markersRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "body must be a markers request: "+err.Error())
			return
		}
		if err := req.validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
		now := config.Now()
		found, err := lanes(r.Context(), req.DB, req.Table, req.Projects, now.AddDate(0, 0, -req.Days))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "cannot read the lanes: "+err.Error())
			return
		}
		series := chartSeries(producer.Instance, req, found)
		if len(series) > maxMarkerSeries {
			slog.Warn("incidents: too many series for markers", "series", len(series), "table", req.Table)
			series = series[:maxMarkerSeries]
		}
		markers, err := detectiveMarkers(r.Context(), config, person, series, now.AddDate(0, 0, -req.Days), now.AddDate(0, 0, 1))
		if statusError, isStatus := errors.AsType[*contract.StatusError](err); isStatus {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(statusError.Status)
			_, _ = w.Write(statusError.Body)
			return
		}
		if err != nil {
			slog.Warn("incidents: cannot read the markers", "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Detective is unavailable")
			return
		}
		writeJSON(w, map[string]any{"items": markers})
	})
}

func detectiveMarkers(ctx context.Context, config Config, person string, series []contract.Series, from, to time.Time) ([]chartMarker, error) {
	markers := []chartMarker{}
	if len(series) == 0 {
		return markers, nil
	}
	query := map[string]any{"series": series, "fromTime": from.UTC().Format(time.RFC3339), "toTime": to.UTC().Format(time.RFC3339)}
	for range maxMarkerPages {
		var page markersPage
		if err := config.call(ctx, http.MethodPost, Path+"/markers", person, query, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Items {
			if m.SeriesIndex < 0 || m.SeriesIndex >= len(series) {
				continue
			}
			s := series[m.SeriesIndex]
			markers = append(markers, chartMarker{
				Project: s.Project, Metric: s.Metric, BuildID: m.Run.BuildID, BuildNumber: m.Run.BuildNumber, ObservedAt: m.Run.ObservedAt,
				Key: m.Key, Status: m.Status, Health: m.Health, Role: m.Role, MarkerKind: m.MarkerKind, Severity: m.Severity, Resolution: m.Resolution,
			})
		}
		if page.NextCursor == "" {
			return markers, nil
		}
		query["cursor"] = page.NextCursor
	}
	return markers, nil
}
