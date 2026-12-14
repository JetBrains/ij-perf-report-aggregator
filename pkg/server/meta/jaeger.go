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
	"maps"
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
	Url string `json:"url"`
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

		// concurrent clicks on the same test would otherwise push the same trace twice;
		// a multi-gigabyte file takes minutes to stream, hence the long timeout that outlives the request
		key := strconv.Itoa(params.BuildId) + "|" + params.ProjectName
		result, err, _ := jaegerUploads.Do(key, func() (any, error) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(request.Context()), 15*time.Minute)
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
		if err := json.NewEncoder(writer).Encode(JaegerTraceResponse{Url: jaeger.searchUrl(traceIds)}); err != nil {
			slog.Error("failed to write Jaeger trace response", "buildId", params.BuildId, "project", params.ProjectName, "error", err)
		}
	}
}

func uploadTestTracesToJaeger(ctx context.Context, buildId int, projectName string) ([]string, error) {
	dir := replaceSpecialCharactersWithHyphens(projectName)
	children, err := teamCityClient.getArtifactChildren(ctx, buildId, dir)
	if err != nil {
		return nil, fmt.Errorf("cannot list TeamCity artifacts of %s: %w", dir, err)
	}

	var traceIds, pushedMarkers []string
	for _, child := range children {
		if !strings.HasPrefix(child, "logs-") || !strings.HasSuffix(child, ".zip") {
			continue
		}
		artifactPath := dir + "/" + child + "!/" + otelArtifactName
		markerId := jaegerTraceId(buildId, artifactPath, "marker")
		traceCount, exists, err := jaeger.markerTraceCount(ctx, markerId)
		if err != nil {
			return nil, err
		}
		if !exists {
			traceCount, err = pushOtelFile(ctx, buildId, artifactPath)
			if errors.Is(err, errOtelFileNotInArchive) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if err := jaeger.pushMarker(ctx, markerId, traceCount); err != nil {
				return nil, err
			}
			pushedMarkers = append(pushedMarkers, markerId)
		}
		for i := range traceCount {
			traceIds = append(traceIds, jaegerTraceId(buildId, artifactPath, strconv.Itoa(i)))
		}
	}
	if len(traceIds) == 0 {
		return nil, errNoOtelFile
	}
	if err := jaeger.waitForTraces(ctx, pushedMarkers); err != nil {
		return nil, err
	}
	return traceIds, nil
}

// pushOtelFile streams the file from TeamCity to Jaeger and returns the number of pushed traces.
// The file can be gigabytes, so it is never held in memory as a whole.
func pushOtelFile(ctx context.Context, buildId int, artifactPath string) (int, error) {
	resp, err := teamCityClient.getDownloadArtifactResponse(ctx, buildId, artifactPath)
	if errors.Is(err, errArtifactNotFound) {
		return 0, errOtelFileNotInArchive
	}
	if err != nil {
		return 0, fmt.Errorf("cannot download %s from TeamCity: %w", artifactPath, err)
	}
	defer resp.Body.Close()

	traceCount, err := streamJaegerFile(resp.Body, otlpBatchSpans, func(traceIndex int, processes map[string]jaegerProcess, spans []jaegerSpan) error {
		traceId := jaegerTraceId(buildId, artifactPath, strconv.Itoa(traceIndex))
		return jaeger.push(ctx, jaegerToOtlp(traceId, jaegerTrace{Spans: spans, Processes: processes}))
	})
	if err != nil {
		return 0, fmt.Errorf("cannot push %s to Jaeger: %w", artifactPath, err)
	}
	return traceCount, nil
}

// Spans are pushed in batches: Jaeger merges spans of one trace ID from separate requests,
// and a batch keeps both the memory and the OTLP request size bounded.
const otlpBatchSpans = 5000

// streamJaegerFile decodes a Jaeger JSON export span by span and calls push for every batch of at most batchSize spans.
// It relies on the IDE writing "processes" before "spans", so the spans can be converted while streaming.
// Traces without spans are skipped and do not get an index. It returns the number of traces with spans.
func streamJaegerFile(r io.Reader, batchSize int, push func(traceIndex int, processes map[string]jaegerProcess, spans []jaegerSpan) error) (int, error) {
	dec := json.NewDecoder(r)
	traceCount := 0
	err := decodeObject(dec, func(key string) error {
		if key != "data" {
			return skipValue(dec)
		}
		return decodeArray(dec, func() error {
			var processes map[string]jaegerProcess
			hasSpans := false
			err := decodeObject(dec, func(key string) error {
				switch key {
				case "processes":
					return dec.Decode(&processes)
				case "spans":
					if processes == nil {
						return errors.New(`"processes" must precede "spans"`)
					}
					batch := make([]jaegerSpan, 0, batchSize)
					flush := func() error {
						if len(batch) == 0 {
							return nil
						}
						hasSpans = true
						err := push(traceCount, processes, batch)
						batch = batch[:0]
						return err
					}
					err := decodeArray(dec, func() error {
						batch = append(batch, jaegerSpan{})
						if err := dec.Decode(&batch[len(batch)-1]); err != nil {
							return err
						}
						if len(batch) == batchSize {
							return flush()
						}
						return nil
					})
					if err != nil {
						return err
					}
					return flush()
				default:
					return skipValue(dec)
				}
			})
			if hasSpans {
				traceCount++
			}
			return err
		})
	})
	return traceCount, err
}

func decodeObject(dec *json.Decoder, onKey func(key string) error) error {
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return fmt.Errorf("expected an object key, got %v", token)
		}
		if err := onKey(key); err != nil {
			return err
		}
	}
	return expectDelim(dec, '}')
}

func decodeArray(dec *json.Decoder, onElement func() error) error {
	if err := expectDelim(dec, '['); err != nil {
		return err
	}
	for dec.More() {
		if err := onElement(); err != nil {
			return err
		}
	}
	return expectDelim(dec, ']')
}

func expectDelim(dec *json.Decoder, delim json.Delim) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	if token != delim {
		return fmt.Errorf("expected %v, got %v", delim, token)
	}
	return nil
}

// skipValue consumes the next value token by token, so skipping a large value does not buffer it.
func skipValue(dec *json.Decoder) error {
	depth := 0
	for {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

// jaegerTraceId is derived from the artifact, so a repeated click finds the already pushed trace instead of
// duplicating it, and traces of different builds never collide.
func jaegerTraceId(buildId int, artifactPath string, suffix string) string {
	sum := sha256.Sum256([]byte(strconv.Itoa(buildId) + "|" + artifactPath + "|" + suffix))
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

func (c *jaegerClient) push(ctx context.Context, request otlpRequest) error {
	body, err := json.Marshal(request)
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
	return nil
}

// The marker is a one-span trace pushed after all traces of a file, so its presence means the upload completed
// (an interrupted upload is redone instead of leaving a truncated trace), and it is cheap to look up
// while the traces themselves can be gigabytes.
const (
	markerServiceName   = "ij-perf-upload-marker"
	markerTraceCountTag = "ij_perf.trace_count"
)

func (c *jaegerClient) pushMarker(ctx context.Context, markerId string, traceCount int) error {
	serviceName := markerServiceName
	count := strconv.Itoa(traceCount)
	now := strconv.FormatInt(time.Now().UnixNano(), 10)
	return c.push(ctx, otlpRequest{ResourceSpans: []otlpResourceSpans{{
		Resource: otlpResource{Attributes: []otlpKV{{Key: "service.name", Value: otlpAnyValue{StringValue: &serviceName}}}},
		ScopeSpans: []otlpScopeSpans{{Spans: []otlpSpan{{
			TraceId:           markerId,
			SpanId:            "0000000000000001",
			Name:              "upload",
			Kind:              otlpSpanKindInternal,
			StartTimeUnixNano: now,
			EndTimeUnixNano:   now,
			Attributes:        []otlpKV{{Key: markerTraceCountTag, Value: otlpAnyValue{IntValue: &count}}},
		}}}},
	}}})
}

// markerTraceCount returns the trace count recorded by the marker, and false if there is no marker yet.
func (c *jaegerClient) markerTraceCount(ctx context.Context, markerId string) (int, bool, error) {
	resp, err := c.getTrace(ctx, markerId)
	if errors.Is(err, errTraceNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	var file jaegerFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return 0, false, fmt.Errorf("cannot parse Jaeger upload marker: %w", err)
	}
	count, err := parseMarkerTraceCount(file)
	return count, err == nil, err
}

func parseMarkerTraceCount(file jaegerFile) (int, error) {
	for _, trace := range file.Data {
		for _, span := range trace.Spans {
			for _, tag := range span.Tags {
				if tag.Key == markerTraceCountTag {
					var count int
					if err := json.Unmarshal(tag.Value, &count); err != nil {
						return 0, fmt.Errorf("invalid %s: %w", markerTraceCountTag, err)
					}
					return count, nil
				}
			}
		}
	}
	return 0, fmt.Errorf("jaeger upload marker has no %s", markerTraceCountTag)
}

// waitForTraces waits until the given traces are queryable (ingestion is asynchronous), so the link does not
// open an empty page.
func (c *jaegerClient) waitForTraces(ctx context.Context, traceIds []string) error {
	pending := traceIds
	for range 20 {
		var stillPending []string
		for _, traceId := range pending {
			resp, err := c.getTrace(ctx, traceId)
			if errors.Is(err, errTraceNotFound) {
				stillPending = append(stillPending, traceId)
				continue
			}
			if err != nil {
				return err
			}
			resp.Body.Close()
		}
		pending = stillPending
		if len(pending) == 0 {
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

var errTraceNotFound = errors.New("trace not found in Jaeger")

// getTrace returns errTraceNotFound if Jaeger has no such trace. The caller closes the body.
func (c *jaegerClient) getTrace(ctx context.Context, traceId string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseUrl+"/api/traces/"+traceId, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot query Jaeger: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp, nil
	case http.StatusNotFound:
		resp.Body.Close()
		return nil, errTraceNotFound
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("jaeger trace lookup failed: %s", resp.Status)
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

	processIds := slices.Sorted(maps.Keys(spansByProcess))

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
