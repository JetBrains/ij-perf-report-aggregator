package mcp

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MeasurementsPath serves getMeasurements of the quality incidents contract (Quality-Incidents-MVP.openapi.yaml):
// Detective reads the comparable runs of a series after a fix to decide whether the metric recovered.
const MeasurementsPath = "/api/v1/perf/measurements/query"

const (
	maxMeasurementsBody = 64 << 10
	// The incidents contract's maximum of RecoveryQuery.limit.
	maxMeasurementsLimit = 100
	maxFieldLength       = 160
)

// MeasurementsConfig is who may read measurements and how runs are named. Tokens are the bearer tokens of the
// recovery reader (INCIDENT_RECOVERY_TOKENS, comma-separated); with none the endpoint answers 401 to everyone. CI
// is the run's ci in the answer (INCIDENT_CI_ID, default "teamcity"): the same name the detector's observations use.
type MeasurementsConfig struct {
	Tokens []string
	CI     string
}

// recoverySeries is the incidents contract's Series. Unit, better and statistic describe the series; they do not
// filter: IJ Perf stores one value per run and metric.
type recoverySeries struct {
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

type recoveryQuery struct {
	Series    *recoverySeries `json:"series"`
	AfterTime string          `json:"afterTime"`
	Limit     int             `json:"limit"`
	Cursor    string          `json:"cursor,omitempty"`
}

type recoveryRun struct {
	CI               string `json:"ci"`
	BuildID          string `json:"buildId"`
	RunKey           string `json:"runKey"`
	InstallerBuildID string `json:"installerBuildId,omitempty"`
	BuildNumber      string `json:"buildNumber,omitempty"`
	ObservedAt       string `json:"observedAt"`
	URL              string `json:"url,omitempty"`
}

type recoveryMeasure struct {
	Run   recoveryRun `json:"run"`
	Value float64     `json:"value"`
}

type recoveryMeasurements struct {
	Items      []recoveryMeasure `json:"items"`
	AsOf       string            `json:"asOf"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

type contractError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// measurementsCursor is the position after the last run of a page: its generated_time (Unix seconds) and build id.
type measurementsCursor struct {
	Time    int64  `json:"t"`
	BuildID uint32 `json:"b"`
}

func (c measurementsCursor) encode() string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"t":%d,"b":%d}`, c.Time, c.BuildID))
}

func decodeMeasurementsCursor(text string) (measurementsCursor, error) {
	var c measurementsCursor
	data, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Time <= 0 {
		return c, errors.New("cursor is not one this endpoint returned")
	}
	return c, nil
}

func (s *service) measurementsHandler(config MeasurementsConfig) http.Handler {
	ci := config.CI
	if ci == "" {
		ci = "teamcity"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeContractError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if !acceptedToken(config.Tokens, r.Header.Get("Authorization")) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeContractError(w, http.StatusUnauthorized, "unauthenticated", "missing or invalid service token")
			return
		}
		query, err := readRecoveryQuery(r)
		if err != nil {
			writeContractError(w, http.StatusBadRequest, "invalid", err.Error())
			return
		}
		answer, err := s.queryMeasurements(r, query, ci)
		if err != nil {
			if invalid, ok := errors.AsType[invalidQueryError](err); ok {
				writeContractError(w, http.StatusBadRequest, "invalid", invalid.Error())
				return
			}
			slog.Error("measurements query failed", "error", err)
			writeContractError(w, http.StatusServiceUnavailable, "unavailable", "measurements are temporarily unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			slog.Error("measurements: failed to encode response", "error", err)
		}
	})
}

// invalidQueryError is a request error found while resolving the series (an unknown table).
type invalidQueryError struct{ error }

func acceptedToken(tokens []string, header string) bool {
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return false
	}
	presented := []byte(strings.TrimSpace(header[len(prefix):]))
	accepted := false
	for _, token := range tokens {
		// every token is compared, so the timing does not tell which one matched
		if token != "" && subtle.ConstantTimeCompare([]byte(token), presented) == 1 {
			accepted = true
		}
	}
	return accepted
}

func readRecoveryQuery(r *http.Request) (recoveryQuery, error) {
	var q recoveryQuery
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxMeasurementsBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&q); err != nil {
		return q, fmt.Errorf("body must be a RecoveryQuery: %w", err)
	}
	if q.Series == nil {
		return q, errors.New("series is required")
	}
	if err := q.Series.validate(); err != nil {
		return q, err
	}
	if q.Limit < 1 || q.Limit > maxMeasurementsLimit {
		return q, fmt.Errorf("limit must be between 1 and %d", maxMeasurementsLimit)
	}
	if _, err := time.Parse(time.RFC3339, q.AfterTime); err != nil {
		return q, errors.New("afterTime must be an RFC 3339 date-time")
	}
	if len(q.Cursor) > maxFieldLength {
		return q, errors.New("cursor is too long")
	}
	return q, nil
}

func (s *recoverySeries) validate() error {
	required := []struct{ name, value string }{
		{"instance", s.Instance},
		{"db", s.DB},
		{"table", s.Table},
		{"project", s.Project},
		{"metric", s.Metric},
		{"branch", s.Branch},
		{"machine", s.Machine},
		{"mode", s.Mode},
		{"buildType", s.BuildType},
		{"unit", s.Unit},
		{"better", s.Better},
		{"statistic", s.Statistic},
	}
	for _, field := range required {
		if field.value == "" {
			return fmt.Errorf("series.%s is required", field.name)
		}
	}
	switch s.Better {
	case "LOWER", "HIGHER", "UNKNOWN":
	default:
		return errors.New("series.better must be LOWER, HIGHER or UNKNOWN")
	}
	return nil
}

// queryMeasurements reads the runs of one lane after afterTime, oldest first, one per build. The series pins the
// table, so the query reads one table and prunes by generated_time.
func (s *service) queryMeasurements(r *http.Request, q recoveryQuery, ci string) (recoveryMeasurements, error) {
	ctx := r.Context()
	after, _ := time.Parse(time.RFC3339, q.AfterTime)
	from := measurementsCursor{Time: after.Unix()}
	exclusiveTime := true
	if q.Cursor != "" {
		cursor, err := decodeMeasurementsCursor(q.Cursor)
		if err != nil {
			return recoveryMeasurements{}, invalidQueryError{err}
		}
		from, exclusiveTime = cursor, false
	}

	tables, err := s.resolveTables(ctx, q.Series.DB, q.Series.Table)
	if err != nil {
		return recoveryMeasurements{}, invalidQueryError{err}
	}
	filter := laneFilter{Machine: q.Series.Machine, Mode: q.Series.Mode, BuildType: q.Series.BuildType}
	if tables, err = filter.tables(tables); err != nil {
		return recoveryMeasurements{}, invalidQueryError{err}
	}
	table := tables[0]

	var sb strings.Builder
	fmt.Fprintf(&sb, "select toInt64(toUnixTimestamp(generated_time)) as ts, tc_build_id as build_id, toFloat64(m_value) as value, "+
		"%s, %s as inst_id from %s.%s array join `measures.name` as m_name, `measures.value` as m_value "+
		"where project = ? and has(`measures.name`, ?) and m_name = ? and branch = ?",
		buildComponentsColumns(table), installerIDColumnSQL(table), table.Database, table.Table)
	args := []any{q.Series.Project, q.Series.Metric, q.Series.Metric, q.Series.Branch}
	if exclusiveTime {
		sb.WriteString(" and generated_time > toDateTime(?)")
		args = append(args, from.Time)
	} else {
		sb.WriteString(" and generated_time >= toDateTime(?) and (toInt64(toUnixTimestamp(generated_time)), tc_build_id) > (?, ?)")
		args = append(args, from.Time, from.Time, from.BuildID)
	}
	args = filter.appendSQL(&sb, args)
	// One value per build: a report stored twice must not count as two comparable runs.
	sb.WriteString(" order by ts, build_id limit 1 by build_id limit ?")
	args = append(args, q.Limit+1)

	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return recoveryMeasurements{}, fmt.Errorf("query %s.%s: %w", table.Database, table.Table, err)
	}
	defer rows.Close()
	answer := recoveryMeasurements{Items: []recoveryMeasure{}, AsOf: s.now().UTC().Format(time.RFC3339)}
	var last measurementsCursor
	for rows.Next() {
		var ts int64
		var buildID, installerID uint32
		var bc1, bc2, bc3 uint16
		var value float64
		if err := rows.Scan(&ts, &buildID, &value, &bc1, &bc2, &bc3, &installerID); err != nil {
			return recoveryMeasurements{}, fmt.Errorf("scan: %w", err)
		}
		if len(answer.Items) == q.Limit {
			answer.NextCursor = last.encode()
			break
		}
		answer.Items = append(answer.Items, recoveryMeasure{Run: recoveryRunOf(ci, ts, buildID, installerID, formatBuildNumber(bc1, bc2, bc3)), Value: value})
		last = measurementsCursor{Time: ts, BuildID: buildID}
	}
	return answer, rows.Err()
}

func buildComponentsColumns(r tableRef) string {
	if r.HasBuildComponents {
		return correctedBuildComponentsSQL
	}
	return absentBuildComponentsSQL
}

// recoveryRunOf names a run as the detector's observations do: IJ Perf keeps one run per build and series, so the
// build id is also the run key.
func recoveryRunOf(ci string, ts int64, buildID, installerID uint32, buildNumber string) recoveryRun {
	id := strconv.FormatUint(uint64(buildID), 10)
	run := recoveryRun{
		CI:          ci,
		BuildID:     id,
		RunKey:      id,
		BuildNumber: buildNumber,
		ObservedAt:  time.Unix(ts, 0).UTC().Format(time.RFC3339),
		URL:         teamCityBaseURL + "/viewLog.html?buildId=" + id,
	}
	if installerID != 0 {
		run.InstallerBuildID = strconv.FormatUint(uint64(installerID), 10)
	}
	return run
}

func writeContractError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(contractError{Code: code, Message: message}); err != nil {
		slog.Error("measurements: failed to encode error", "error", err)
	}
}
