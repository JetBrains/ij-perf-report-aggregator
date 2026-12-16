package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadMcpCall(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("p", maxLoggedMcpValue+10)
	tests := []struct {
		name     string
		method   string
		path     string
		body     string
		expected mcpCall
	}{
		{
			name:     "initialize names the client",
			body:     `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"perf-bot","version":"1.4"}}}`,
			expected: mcpCall{method: "initialize", client: "perf-bot 1.4"},
		},
		{
			name:     "a tool call names the tool and the project",
			path:     mcpPath + "/",
			body:     `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"check_step","arguments":{"project":"kotlin/highlight","tc_build_id":1}}}`,
			expected: mcpCall{method: "tools/call", tool: "check_step", project: "kotlin/highlight"},
		},
		{
			name:     "a tool without a project",
			body:     `{"method":"tools/call","params":{"name":"compare_branches","arguments":{"projects":["a","b"]}}}`,
			expected: mcpCall{method: "tools/call", tool: "compare_branches"},
		},
		{
			name:     "another method",
			body:     `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
			expected: mcpCall{method: "tools/list"},
		},
		{
			name:     "the first message of a batch",
			body:     ` [{"method":"notifications/initialized"},{"method":"tools/list"}]`,
			expected: mcpCall{method: "notifications/initialized"},
		},
		{
			name:     "a long value is cut",
			body:     `{"method":"tools/call","params":{"name":"list_builds","arguments":{"project":"` + long + `"}}}`,
			expected: mcpCall{method: "tools/call", tool: "list_builds", project: long[:maxLoggedMcpValue] + "…"},
		},
		{name: "not JSON", body: "hello"},
		{name: "an empty body"},
		{name: "a body that is too long", body: `{"method":"tools/list","padding":"` + strings.Repeat("x", maxInspectedMcpBody) + `"}`},
		{name: "another path", path: "/api/meta/accidents", body: `{"method":"tools/list"}`},
		{name: "another HTTP method", method: http.MethodDelete, body: `{"method":"tools/list"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			method, path := test.method, test.path
			if method == "" {
				method = http.MethodPost
			}
			if path == "" {
				path = mcpPath
			}
			request := httptest.NewRequest(method, path, strings.NewReader(test.body))

			assert.Equal(t, test.expected, readMcpCall(request))

			// the handler still reads the whole body
			body, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			assert.Equal(t, test.body, string(body))
		})
	}
}

func TestMcpCallLogFields(t *testing.T) {
	t.Parallel()
	assert.Empty(t, mcpCall{}.logFields())
	assert.Equal(t,
		[]any{"mcpMethod", "tools/call", "mcpTool", "check_step", "mcpProject", "kotlin/highlight"},
		mcpCall{method: "tools/call", tool: "check_step", project: "kotlin/highlight"}.logFields())
}

func TestUnauthenticatedMcpCallReachesTheHandlerWhole(t *testing.T) {
	t.Parallel()
	p := newProviders(t)
	message := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_tables","arguments":{}}}`
	var received string
	handler := NewMiddleware(p.config(ModeLog), func(string) bool { return false })(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		assert.NoError(t, err)
		received = string(body)
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, mcpPath, strings.NewReader(message)))

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, message, received)
}
