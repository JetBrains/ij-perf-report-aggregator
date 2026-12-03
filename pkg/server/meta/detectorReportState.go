package meta

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// maxDetectorReportStateSize is far above the state of a report: the names of a few hundred tests.
const maxDetectorReportStateSize = 4 << 20

func detectorReportName(writer http.ResponseWriter, request *http.Request) (string, bool) {
	report := request.URL.Query().Get("report")
	if report == "" || len(report) > 255 {
		http.Error(writer, "the report parameter is required and is at most 255 characters", http.StatusBadRequest)
		return "", false
	}
	return report, true
}

// CreateGetDetectorReportStateHandler returns the JSON that the degradation detector stored for the report in its
// last run, and 404 when it has not stored any.
func CreateGetDetectorReportStateHandler(metaDb *pgxpool.Pool) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		report, ok := detectorReportName(writer, request)
		if !ok {
			return
		}
		var state []byte
		err := metaDb.QueryRow(request.Context(), "SELECT state FROM detector_report_state WHERE report=$1", report).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			writer.WriteHeader(http.StatusNotFound)
			return
		}
		if err != nil {
			slog.Error("unable to get the detector report state", "error", err, "report", report)
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if _, err = writer.Write(state); err != nil {
			slog.Error("unable to write response", "error", err)
		}
	}
}

// CreatePostDetectorReportStateHandler stores the JSON of the body as the state of the report, over the previous one.
func CreatePostDetectorReportStateHandler(metaDb *pgxpool.Pool) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		report, ok := detectorReportName(writer, request)
		if !ok {
			return
		}
		state, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maxDetectorReportStateSize))
		if err != nil {
			http.Error(writer, "cannot read the body", http.StatusBadRequest)
			return
		}
		if !json.Valid(state) {
			http.Error(writer, "the body is not JSON", http.StatusBadRequest)
			return
		}
		_, err = metaDb.Exec(request.Context(),
			"INSERT INTO detector_report_state (report, state) VALUES ($1, $2) "+
				"ON CONFLICT (report) DO UPDATE SET state = EXCLUDED.state, updated_at = now()", report, state)
		if err != nil {
			slog.Error("unable to store the detector report state", "error", err, "report", report)
			writer.WriteHeader(http.StatusInternalServerError)
			return
		}
		writer.WriteHeader(http.StatusNoContent)
	}
}
