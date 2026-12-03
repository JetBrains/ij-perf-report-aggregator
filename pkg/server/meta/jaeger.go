package meta

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

const defaultJaegerURL = "https://jaeger-dev.labs.jb.gg"

// The IDE exports its spans to opentelemetry.json inside each logs-*.zip of a test (Jaeger JSON format).
// Jaeger UI can only load such a file by drag-and-drop, so the trace is pushed to Jaeger over OTLP
// and the dashboard links to it by trace ID.
const otelArtifactName = "opentelemetry.json"

var (
	jaeger        = newJaegerClient(cmp.Or(os.Getenv("JAEGER_URL"), defaultJaegerURL))
	jaegerUploads singleflight.Group
	errNoOtelFile = errors.New("no " + otelArtifactName + " found in the test artifacts")
	// a logs-*.zip without opentelemetry.json, e.g. a run that failed before the export
	errOtelFileNotInArchive = errors.New(otelArtifactName + " is not in the archive")
)

type JaegerTraceRequest struct {
	BuildId     int    `json:"buildId"`
	ProjectName string `json:"projectName"`
}

type JaegerTraceResponse struct {
	Url      string   `json:"url"`
	TraceIds []string `json:"traceIds"`
}

func CreatePostJaegerTrace() http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		var params JaegerTraceRequest
		defer request.Body.Close()
		if err := json.NewDecoder(request.Body).Decode(&params); err != nil {
			http.Error(writer, "Invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if params.BuildId == 0 || params.ProjectName == "" {
			http.Error(writer, "buildId and projectName are required", http.StatusBadRequest)
			return
		}

		// concurrent clicks on the same test would otherwise push the same trace twice
		key := strconv.Itoa(params.BuildId) + "|" + params.ProjectName
		result, err, _ := jaegerUploads.Do(key, func() (any, error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 2*time.Minute)
			defer cancel()
			return uploadTestTracesToJaeger(ctx, params.BuildId, params.ProjectName)
		})
		if err != nil {
			if errors.Is(err, errNoOtelFile) {
				http.Error(writer, err.Error(), http.StatusNotFound)
				return
			}
			slog.Error("failed to upload trace to Jaeger", "buildId", params.BuildId, "project", params.ProjectName, "error", err)
			http.Error(writer, err.Error(), http.StatusInternalServerError)
			return
		}

		traceIds, ok := result.([]string)
		if !ok {
			http.Error(writer, "unexpected upload result", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(writer).Encode(JaegerTraceResponse{Url: jaeger.searchUrl(traceIds), TraceIds: traceIds})
	}
}

func uploadTestTracesToJaeger(ctx context.Context, buildId int, projectName string) ([]string, error) {
	dir := replaceSpecialCharactersWithHyphens(projectName)
	children, err := teamCityClient.getArtifactChildren(ctx, buildId, dir)
	if err != nil {
		return nil, fmt.Errorf("cannot list TeamCity artifacts of %s: %w", dir, err)
	}

	var traceIds []string
	for _, child := range children {
		if !strings.HasPrefix(child, "logs-") || !strings.HasSuffix(child, ".zip") {
			continue
		}
		artifactPath := dir + "/" + child + "!/" + otelArtifactName
		file, err := downloadOtelFile(ctx, buildId, artifactPath)
		if errors.Is(err, errOtelFileNotInArchive) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, trace := range file.Data {
			traceId := jaegerTraceId(buildId, artifactPath, trace.TraceID)
			if err := jaeger.ensureTrace(ctx, traceId, trace); err != nil {
				return nil, err
			}
			traceIds = append(traceIds, traceId)
		}
	}
	if len(traceIds) == 0 {
		return nil, errNoOtelFile
	}
	return traceIds, nil
}

func downloadOtelFile(ctx context.Context, buildId int, artifactPath string) (*jaegerFile, error) {
	resp, err := teamCityClient.makeRequest(ctx, fmt.Sprintf("/app/rest/builds/id:%d/artifacts/content/%s", buildId, artifactPath), nil)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			return nil, errOtelFileNotInArchive
		}
		return nil, fmt.Errorf("cannot download %s from TeamCity: %w", artifactPath, err)
	}
	var file jaegerFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %w", artifactPath, err)
	}
	return &file, nil
}

// jaegerTraceId is derived from the artifact, so a repeated click finds the already pushed trace instead of
// duplicating it, and traces of different builds never collide even if the IDE reused an ID.
func jaegerTraceId(buildId int, artifactPath string, originalTraceId string) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(buildId) + "|" + artifactPath + "|" + originalTraceId))
	return hex.EncodeToString(sum[:16])
}

type jaegerClient struct {
	baseUrl string
	http    *http.Client
}

func newJaegerClient(baseUrl string) *jaegerClient {
	return &jaegerClient{baseUrl: strings.TrimSuffix(baseUrl, "/"), http: &http.Client{Timeout: 60 * time.Second}}
}

func (c *jaegerClient) searchUrl(traceIds []string) string {
	query := url.Values{"traceID": traceIds}
	return c.baseUrl + "/search?" + query.Encode()
}

func (c *jaegerClient) ensureTrace(ctx context.Context, traceId string, trace jaegerTrace) error {
	exists, err := c.traceExists(ctx, traceId)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	body, err := json.Marshal(jaegerToOtlp(traceId, trace))
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseUrl+"/v1/traces", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot push trace to Jaeger: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("jaeger rejected the trace: %s %s", resp.Status, respBody)
	}

	// ingestion is asynchronous: wait until the trace is queryable so the link does not open an empty page
	for range 20 {
		exists, err = c.traceExists(ctx, traceId)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}

func (c *jaegerClient) traceExists(ctx context.Context, traceId string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseUrl+"/api/traces/"+traceId, http.NoBody)
	if err != nil {
		return false, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false, fmt.Errorf("cannot query Jaeger: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("jaeger trace lookup failed: %s", resp.Status)
	}
}

type jaegerFile struct {
	Data []jaegerTrace `json:"data"`
}

type jaegerTrace struct {
	TraceID   string                   `json:"traceID"`
	Spans     []jaegerSpan             `json:"spans"`
	Processes map[string]jaegerProcess `json:"processes"`
}

type jaegerProcess struct {
	ServiceName string     `json:"serviceName"`
	Tags        []jaegerKV `json:"tags"`
}

type jaegerSpan struct {
	SpanID        string      `json:"spanID"`
	OperationName string      `json:"operationName"`
	References    []jaegerRef `json:"references"`
	StartTime     int64       `json:"startTime"` // microseconds
	Duration      int64       `json:"duration"`  // microseconds
	Tags          []jaegerKV  `json:"tags"`
	Logs          []jaegerLog `json:"logs"`
	ProcessID     string      `json:"processID"`
}

type jaegerRef struct {
	RefType string `json:"refType"`
	SpanID  string `json:"spanID"`
}

type jaegerLog struct {
	Timestamp int64      `json:"timestamp"`
	Fields    []jaegerKV `json:"fields"`
}

type jaegerKV struct {
	Key   string          `json:"key"`
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// OTLP/JSON (https://opentelemetry.io/docs/specs/otlp/#json-protobuf-encoding)

type otlpRequest struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource   otlpResource     `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpResource struct {
	Attributes []otlpKV `json:"attributes"`
}

type otlpScopeSpans struct {
	Spans []otlpSpan `json:"spans"`
}

type otlpSpan struct {
	TraceId           string      `json:"traceId"`
	SpanId            string      `json:"spanId"`
	ParentSpanId      string      `json:"parentSpanId,omitempty"`
	Name              string      `json:"name"`
	Kind              int         `json:"kind"`
	StartTimeUnixNano string      `json:"startTimeUnixNano"`
	EndTimeUnixNano   string      `json:"endTimeUnixNano"`
	Attributes        []otlpKV    `json:"attributes,omitempty"`
	Events            []otlpEvent `json:"events,omitempty"`
	Links             []otlpLink  `json:"links,omitempty"`
}

type otlpEvent struct {
	TimeUnixNano string   `json:"timeUnixNano"`
	Name         string   `json:"name"`
	Attributes   []otlpKV `json:"attributes,omitempty"`
}

type otlpLink struct {
	TraceId string `json:"traceId"`
	SpanId  string `json:"spanId"`
}

type otlpKV struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpAnyValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	IntValue    *string  `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
}

const otlpSpanKindInternal = 1

// jaegerToOtlp puts all spans under traceId: the IDE gives spans of one export different trace IDs, while
// Jaeger UI shows a loaded file entry as a single trace, and so should the pushed copy.
func jaegerToOtlp(traceId string, trace jaegerTrace) otlpRequest {
	spansByProcess := map[string][]otlpSpan{}
	for _, span := range trace.Spans {
		otlp := otlpSpan{
			TraceId:           traceId,
			SpanId:            span.SpanID,
			Name:              span.OperationName,
			Kind:              otlpSpanKindInternal,
			StartTimeUnixNano: microsToNanos(span.StartTime),
			EndTimeUnixNano:   microsToNanos(span.StartTime + span.Duration),
			Attributes:        toOtlpAttributes(span.Tags),
		}
		for _, ref := range span.References {
			if ref.RefType == "CHILD_OF" && otlp.ParentSpanId == "" {
				otlp.ParentSpanId = ref.SpanID
			} else {
				otlp.Links = append(otlp.Links, otlpLink{TraceId: traceId, SpanId: ref.SpanID})
			}
		}
		for _, log := range span.Logs {
			name := "log"
			attributes := make([]otlpKV, 0, len(log.Fields))
			for _, kv := range toOtlpAttributes(log.Fields) {
				if kv.Key == "event" && kv.Value.StringValue != nil {
					name = *kv.Value.StringValue
				} else {
					attributes = append(attributes, kv)
				}
			}
			otlp.Events = append(otlp.Events, otlpEvent{TimeUnixNano: microsToNanos(log.Timestamp), Name: name, Attributes: attributes})
		}
		spansByProcess[span.ProcessID] = append(spansByProcess[span.ProcessID], otlp)
	}

	processIds := make([]string, 0, len(spansByProcess))
	for id := range spansByProcess {
		processIds = append(processIds, id)
	}
	slices.Sort(processIds)

	result := otlpRequest{ResourceSpans: make([]otlpResourceSpans, 0, len(processIds))}
	for _, id := range processIds {
		process := trace.Processes[id]
		serviceName := cmp.Or(process.ServiceName, "unknown")
		attributes := append([]otlpKV{{Key: "service.name", Value: otlpAnyValue{StringValue: &serviceName}}}, toOtlpAttributes(process.Tags)...)
		result.ResourceSpans = append(result.ResourceSpans, otlpResourceSpans{
			Resource:   otlpResource{Attributes: attributes},
			ScopeSpans: []otlpScopeSpans{{Spans: spansByProcess[id]}},
		})
	}
	return result
}

func microsToNanos(micros int64) string {
	return strconv.FormatInt(micros*1000, 10)
}

func toOtlpAttributes(tags []jaegerKV) []otlpKV {
	result := make([]otlpKV, 0, len(tags))
	for _, tag := range tags {
		result = append(result, otlpKV{Key: tag.Key, Value: toOtlpValue(tag)})
	}
	return result
}

func toOtlpValue(tag jaegerKV) otlpAnyValue {
	switch strings.ToLower(tag.Type) {
	case "bool", "boolean":
		var v bool
		if json.Unmarshal(tag.Value, &v) == nil {
			return otlpAnyValue{BoolValue: &v}
		}
	case "long", "int64":
		var v json.Number
		if json.Unmarshal(tag.Value, &v) == nil {
			s := v.String()
			return otlpAnyValue{IntValue: &s}
		}
	case "float64", "double":
		var v float64
		if json.Unmarshal(tag.Value, &v) == nil {
			return otlpAnyValue{DoubleValue: &v}
		}
	default:
		var v string
		if json.Unmarshal(tag.Value, &v) == nil {
			return otlpAnyValue{StringValue: &v}
		}
	}
	s := string(tag.Value)
	return otlpAnyValue{StringValue: &s}
}
