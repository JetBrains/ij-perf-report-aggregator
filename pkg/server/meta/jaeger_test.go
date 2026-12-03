package meta

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJaegerToOtlp(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../testData/opentelemetry.json")
	require.NoError(t, err)
	var file jaegerFile
	require.NoError(t, json.Unmarshal(raw, &file))
	require.Len(t, file.Data, 1)

	trace := file.Data[0]
	traceId := jaegerTraceId(1151683016, "a/logs-1.zip!/opentelemetry.json", "0")
	assert.Len(t, traceId, 32)

	request := jaegerToOtlp(traceId, trace)
	require.Len(t, request.ResourceSpans, 1)
	resource := request.ResourceSpans[0]
	assert.Equal(t, "service.name", resource.Resource.Attributes[0].Key)
	assert.Equal(t, "IntelliJ IDEA", *resource.Resource.Attributes[0].Value.StringValue)

	spans := resource.ScopeSpans[0].Spans
	require.Len(t, spans, len(trace.Spans))
	withParent := 0
	for _, span := range spans {
		assert.Equal(t, traceId, span.TraceId)
		if span.ParentSpanId != "" {
			withParent++
		}
	}
	assert.Positive(t, withParent)

	first := spans[0]
	assert.Equal(t, trace.Spans[0].OperationName, first.Name)
	assert.Equal(t, "1688519457561318000", first.StartTimeUnixNano)
	assert.Equal(t, "1688519457578929000", first.EndTimeUnixNano)
}

func TestToOtlpValue(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "42", *toOtlpValue(jaegerKV{Type: "long", Value: json.RawMessage(`42`)}).IntValue)
	assert.Equal(t, "x", *toOtlpValue(jaegerKV{Type: "string", Value: json.RawMessage(`"x"`)}).StringValue)
	assert.True(t, *toOtlpValue(jaegerKV{Type: "bool", Value: json.RawMessage(`true`)}).BoolValue)
	assert.InDelta(t, 1.5, *toOtlpValue(jaegerKV{Type: "float64", Value: json.RawMessage(`1.5`)}).DoubleValue, 0)
	assert.Equal(t, "[1]", *toOtlpValue(jaegerKV{Type: "long", Value: json.RawMessage(`[1]`)}).StringValue)
}

func TestJaegerSearchUrl(t *testing.T) {
	t.Parallel()
	u, err := url.Parse(newJaegerClient("https://jaeger.example/").searchUrl([]string{"a", "b"}))
	require.NoError(t, err)
	assert.Equal(t, "/search", u.Path)
	assert.Equal(t, []string{"a", "b"}, u.Query()["traceID"])
}

func TestStreamJaegerFile(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../testData/opentelemetry.json")
	require.NoError(t, err)
	var whole jaegerFile
	require.NoError(t, json.Unmarshal(raw, &whole))

	var streamed []jaegerSpan
	batches := 0
	traceCount, err := streamJaegerFile(bytes.NewReader(raw), 100, func(traceIndex int, processes map[string]jaegerProcess, spans []jaegerSpan) error {
		assert.Equal(t, 0, traceIndex)
		assert.Equal(t, whole.Data[0].Processes, processes)
		assert.LessOrEqual(t, len(spans), 100)
		batches++
		streamed = append(streamed, spans...)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, traceCount)
	assert.Equal(t, 5, batches)
	assert.Equal(t, whole.Data[0].Spans, streamed)
}

func TestStreamJaegerFileRequiresProcessesFirst(t *testing.T) {
	t.Parallel()
	_, err := streamJaegerFile(strings.NewReader(`{"data":[{"spans":[{"spanID":"1"}],"processes":{}}]}`), 10, func(int, map[string]jaegerProcess, []jaegerSpan) error {
		return nil
	})
	require.Error(t, err)
}

func TestStreamJaegerFileSkipsEmptyTraces(t *testing.T) {
	t.Parallel()
	var indexes []int
	traceCount, err := streamJaegerFile(strings.NewReader(`{"data":[{"traceID":"a","processes":{},"spans":[]},{"traceID":"b","processes":{"p1":{"serviceName":"x"}},"spans":[{"spanID":"1"}]}],"extra":{"x":[1,{"y":2}]}}`), 10, func(traceIndex int, _ map[string]jaegerProcess, _ []jaegerSpan) error {
		indexes = append(indexes, traceIndex)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, traceCount)
	assert.Equal(t, []int{0}, indexes)
}

func TestParseMarkerTraceCount(t *testing.T) {
	t.Parallel()
	var file jaegerFile
	require.NoError(t, json.Unmarshal([]byte(`{"data":[{"spans":[{"tags":[{"key":"ij_perf.trace_count","type":"int64","value":3}]}]}]}`), &file))
	count, err := parseMarkerTraceCount(file)
	require.NoError(t, err)
	assert.Equal(t, 3, count)

	_, err = parseMarkerTraceCount(jaegerFile{})
	require.Error(t, err)
}
