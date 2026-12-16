package incidents

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
	"github.com/JetBrains/ij-perf-report-aggregator/pkg/server/meta"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EventsPath receives the outbox events of Detective's quality incidents (a webhook, signed with
// X-Detective-Signature: sha256=<hex HMAC of the body>). It checks its own signature, not a person's credential.
const EventsPath = "/api/incidents/events"

// investigationRequested is the event of an investigation an incident asks for; IJ Perf runs those of its points.
const investigationRequested = "incident.investigation_requested"

type investigationRequest struct {
	ID          string                `json:"id"`
	Operation   string                `json:"operation"`
	LinkID      string                `json:"linkId"`
	Observation *contract.Observation `json:"observation,omitempty"`
}

type incidentEvent struct {
	EventID       string                `json:"eventId"`
	Type          string                `json:"type"`
	Key           string                `json:"key"`
	Version       int                   `json:"version"`
	Investigation *investigationRequest `json:"investigation,omitempty"`
}

// WebhookSecretFromEnv is INCIDENT_WEBHOOK_SECRET, the secret Detective signs its events with
// (DETECTIVE_INCIDENT_WEBHOOK_SECRET there); without it IJ Perf does not take events.
func WebhookSecretFromEnv() []byte {
	return []byte(strings.TrimSpace(os.Getenv("INCIDENT_WEBHOOK_SECRET")))
}

func validSignature(secret, body []byte, header string) bool {
	given, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	decoded, err := hex.DecodeString(given)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), decoded)
}

// EventsHandler takes Detective's signed events and passes an investigation request to dispatcher. A failure that a
// retry may cure answers 503, so that Detective delivers the event again; the dispatcher is idempotent.
func EventsHandler(secret []byte, dispatcher *Dispatcher) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeError(w, http.StatusMethodNotAllowed, "invalid", "use POST")
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		if !validSignature(secret, body, r.Header.Get("X-Detective-Signature")) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "missing or invalid signature")
			return
		}
		var event incidentEvent
		if err := json.Unmarshal(body, &event); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "body must be an incident event: "+err.Error())
			return
		}
		if event.Type == investigationRequested && event.Investigation != nil {
			if err := dispatcher.Requested(r.Context(), event.Key, *event.Investigation); err != nil {
				slog.Warn("incidents: cannot run the investigation, Detective will deliver it again", "error", err, "event", event.EventID)
				writeError(w, http.StatusServiceUnavailable, "unavailable", err.Error())
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// AnalysisStore maps the investigations of incidents to the LLM analyses that run them (incident_analyses).
type AnalysisStore interface {
	ByInvestigation(ctx context.Context, investigationID string) (analysisID int, found bool, err error)
	ByAnalysis(ctx context.Context, analysisID int) (investigationID string, found bool, err error)
	Save(ctx context.Context, investigationID string, analysisID int, incidentKey string) error
}

// Dispatcher runs the investigations of IJ Perf's points as LLM analyses of the degradation and reports their state
// to Detective. A bisect needs the test patterns and commits that IJ Perf's bisect dialog picks, so it is not started
// from an event.
type Dispatcher struct {
	Producer     contract.Producer
	Store        AnalysisStore
	Start        func(ctx context.Context, request meta.LLMAnalysisRequest) (analysisID int, err error)
	Read         func(ctx context.Context, analysisID int) (*meta.LlmAnalysisDetails, error)
	DashboardURL string
}

func (d *Dispatcher) analysisURL(id int) string {
	return d.DashboardURL + "/analyses?analysis=" + strconv.Itoa(id)
}

// Requested starts the analysis of an investigation once and reports it RUNNING, or reports why it cannot run.
func (d *Dispatcher) Requested(ctx context.Context, incidentKey string, inv investigationRequest) error {
	o := inv.Observation
	if o == nil {
		return nil // a failure scope: Detective investigates it itself
	}
	if inv.Operation == "BISECT" {
		return d.Producer.UpdateInvestigation(ctx, inv.ID, contract.InvestigationUpdate{
			State: "FAILED", URL: o.ChartURL,
			Result: "IJ Perf does not start a bisect from an incident: open the chart point and use Bisect, which picks the test patterns and commits.",
		})
	}
	if id, found, err := d.Store.ByInvestigation(ctx, inv.ID); err != nil {
		return err
	} else if found {
		return d.Producer.UpdateInvestigation(ctx, inv.ID, contract.InvestigationUpdate{State: "RUNNING", URL: d.analysisURL(id)})
	}
	if o.PreviousRun == nil || o.Before == nil {
		return d.Producer.UpdateInvestigation(ctx, inv.ID, contract.InvestigationUpdate{
			State: "FAILED", URL: o.ChartURL, Result: "The signal has no previous run: an LLM analysis compares the build with the one before it.",
		})
	}
	id, err := d.Start(ctx, analysisRequest(incidentKey, *o))
	if err != nil {
		return d.Producer.UpdateInvestigation(ctx, inv.ID, contract.InvestigationUpdate{
			State: "FAILED", URL: o.ChartURL, Result: "The LLM analysis did not start: " + err.Error(),
		})
	}
	if err := d.Store.Save(ctx, inv.ID, id, incidentKey); err != nil {
		return fmt.Errorf("save analysis %d of %s: %w", id, inv.ID, err)
	}
	slog.Info("incidents: investigation runs as an LLM analysis", "investigation", inv.ID, "analysis", id, "incident", incidentKey)
	return d.Producer.UpdateInvestigation(ctx, inv.ID, contract.InvestigationUpdate{State: "RUNNING", URL: d.analysisURL(id)})
}

func analysisRequest(incidentKey string, o contract.Observation) meta.LLMAnalysisRequest {
	format := func(v float64) *string {
		text := strconv.FormatFloat(v, 'f', -1, 64)
		return &text
	}
	db, table, chart, user := o.Point.Series.DB, o.Point.Series.Table, o.ChartURL, "Detective "+incidentKey
	request := meta.LLMAnalysisRequest{
		Project:        o.Point.Series.Project,
		Metric:         o.Point.Series.Metric,
		CurrentBuildId: o.Point.Run.BuildID,
		PrevBuildId:    o.PreviousRun.BuildID,
		CurrentValue:   format(o.After.Value),
		PreviousValue:  format(o.Before.Value),
		UserName:       &user,
		DashboardLink:  &chart,
		Db:             &db,
		Table:          &table,
	}
	if at, err := time.Parse(time.RFC3339, o.Point.Run.ObservedAt); err == nil {
		request.RunDate = &at
	}
	return request
}

// Finished reports the result of an analysis that runs an investigation; other analyses are no concern of it.
func (d *Dispatcher) Finished(ctx context.Context, analysisID int, state meta.LlmAnalysisState) {
	investigationID, found, err := d.Store.ByAnalysis(ctx, analysisID)
	if err != nil || !found {
		if err != nil {
			slog.Warn("incidents: cannot find the investigation of an analysis", "error", err, "analysis", analysisID)
		}
		return
	}
	update := contract.InvestigationUpdate{State: "FAILED", URL: d.analysisURL(analysisID), Result: "The LLM analysis failed."}
	if state == meta.LlmAnalysisStateSuccess {
		update.State = "DONE"
		update.Result = "The LLM analysis finished."
		if details, err := d.Read(ctx, analysisID); err == nil && details != nil {
			update.Result = analysisResult(details)
		}
	}
	if err := d.Producer.UpdateInvestigation(ctx, investigationID, update); err != nil {
		slog.Warn("incidents: cannot report the analysis to Detective", "error", err, "analysis", analysisID, "investigation", investigationID)
	}
}

func analysisResult(details *meta.LlmAnalysisDetails) string {
	var parts []string
	if details.LlmComment != nil && strings.TrimSpace(*details.LlmComment) != "" {
		parts = append(parts, strings.TrimSpace(*details.LlmComment))
	}
	if len(details.LlmGuiltyCommits) > 0 {
		parts = append(parts, "Suspected commits: "+strings.Join(details.LlmGuiltyCommits, ", "))
	}
	if len(parts) == 0 {
		return "The LLM analysis found no suspect."
	}
	return strings.Join(parts, "\n")
}

// PgAnalysisStore keeps the mapping in the meta database.
type PgAnalysisStore struct {
	DB *pgxpool.Pool
}

func (s PgAnalysisStore) ByInvestigation(ctx context.Context, investigationID string) (int, bool, error) {
	var id int
	err := s.DB.QueryRow(ctx, "SELECT analysis_id FROM incident_analyses WHERE investigation_id = $1", investigationID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func (s PgAnalysisStore) ByAnalysis(ctx context.Context, analysisID int) (string, bool, error) {
	var id string
	err := s.DB.QueryRow(ctx, "SELECT investigation_id FROM incident_analyses WHERE analysis_id = $1", analysisID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (s PgAnalysisStore) Save(ctx context.Context, investigationID string, analysisID int, incidentKey string) error {
	_, err := s.DB.Exec(ctx, "INSERT INTO incident_analyses (investigation_id, analysis_id, incident_key) VALUES ($1, $2, $3) "+
		"ON CONFLICT (investigation_id) DO NOTHING", investigationID, analysisID, incidentKey)
	return err
}
