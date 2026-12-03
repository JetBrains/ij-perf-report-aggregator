package meta

import (
	"encoding/json"
	"net/url"
	"os"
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
	traceId := jaegerTraceId(1151683016, "a/logs-1.zip!/opentelemetry.json", trace.TraceID)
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
