package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const (
	// a request to /api/mcp is a small JSON-RPC message; a longer body is passed on unread
	maxInspectedMcpBody = 64 << 10
	maxLoggedMcpValue   = 120
)

// mcpCall is what a request to /api/mcp says about its caller: a caller without a credential has only an address
// and a user agent, and "Go-http-client" names nobody.
type mcpCall struct {
	// the JSON-RPC method, such as initialize or tools/call
	method string
	// the name and the version the client states in initialize
	client string
	// the tool of tools/call and the project it asks about, which tells whose tests the caller looks at
	tool    string
	project string
}

type mcpMessage struct {
	Method string `json:"method"`
	Params struct {
		Name       string         `json:"name"`
		Arguments  map[string]any `json:"arguments"`
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	} `json:"params"`
}

// readMcpCall reads the message of a POST to /api/mcp and puts the body back, so that the handler reads it from
// the start. It returns an empty call for another request and for a body that is not a JSON-RPC message.
func readMcpCall(request *http.Request) mcpCall {
	if request.Method != http.MethodPost || strings.TrimSuffix(request.URL.Path, "/") != mcpPath || request.Body == nil {
		return mcpCall{}
	}

	body := request.Body
	head, err := io.ReadAll(io.LimitReader(body, maxInspectedMcpBody+1))
	request.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), body), body}
	if err != nil || len(head) > maxInspectedMcpBody {
		return mcpCall{}
	}

	var message mcpMessage
	if trimmed := bytes.TrimLeft(head, " \t\r\n"); len(trimmed) > 0 && trimmed[0] == '[' {
		// a batch: its first message is enough to tell the caller
		var batch []mcpMessage
		if json.Unmarshal(head, &batch) != nil || len(batch) == 0 {
			return mcpCall{}
		}
		message = batch[0]
	} else if json.Unmarshal(head, &message) != nil {
		return mcpCall{}
	}

	call := mcpCall{method: clipLogged(message.Method)}
	switch message.Method {
	case "initialize":
		call.client = clipLogged(strings.TrimSpace(message.Params.ClientInfo.Name + " " + message.Params.ClientInfo.Version))
	case "tools/call":
		call.tool = clipLogged(message.Params.Name)
		if project, ok := message.Params.Arguments["project"].(string); ok {
			call.project = clipLogged(project)
		}
	}
	return call
}

// logFields are the fields of the call that are known, for the log line of an unauthenticated request.
func (c mcpCall) logFields() []any {
	var fields []any
	for _, field := range []struct{ name, value string }{
		{"mcpMethod", c.method},
		{"mcpClient", c.client},
		{"mcpTool", c.tool},
		{"mcpProject", c.project},
	} {
		if field.value != "" {
			fields = append(fields, field.name, field.value)
		}
	}
	return fields
}

func clipLogged(value string) string {
	if len(value) > maxLoggedMcpValue {
		// a cut in the middle of a character leaves a part of it, which is dropped
		return strings.ToValidUTF8(value[:maxLoggedMcpValue], "") + "…"
	}
	return value
}
