package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type mcpTestHandler struct {
	tools    []MCPTool
	result   any
	callErr  error
	calls    int
	lastName string
	lastArgs json.RawMessage
}

func (h *mcpTestHandler) Tools() []MCPTool { return h.tools }

func (h *mcpTestHandler) CallTool(_ context.Context, name string, arguments json.RawMessage) (any, error) {
	h.calls++
	h.lastName = name
	h.lastArgs = append(json.RawMessage(nil), arguments...)
	if h.callErr != nil {
		return nil, h.callErr
	}
	return h.result, nil
}

func serveMCPForTest(t *testing.T, input string, handler MCPHandler) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := ServeMCP(context.Background(), strings.NewReader(input), &out, handler, "easyGet-test", "test-version")
	return out.String(), err
}

type mcpTestResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeMCPResponses(t *testing.T, output string) []mcpTestResponse {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	out := make([]mcpTestResponse, 0, len(lines))
	for _, line := range lines {
		var resp mcpTestResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("response line is not valid JSON: %q: %v", line, err)
		}
		if resp.JSONRPC != "2.0" {
			t.Fatalf("response jsonrpc=%q, want 2.0", resp.JSONRPC)
		}
		out = append(out, resp)
	}
	return out
}

func TestServeMCPInitializeListCallAndNotificationFraming(t *testing.T) {
	handler := &mcpTestHandler{
		tools: []MCPTool{{
			Name:        "credentials_list",
			Description: "metadata only",
			InputSchema: map[string]any{"type": "object"},
		}},
		result: map[string]any{"ok": true, "secret_echoed": false},
	}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":"init-1","method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"_meta":{"progressToken":"pt"},"name":"credentials_list","arguments":{"refresh":false}}}`,
	}, "\n") + "\n"
	output, err := serveMCPForTest(t, input, handler)
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 3 {
		t.Fatalf("responses=%d, want 3 (notification must not answer): %q", len(responses), output)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(responses[0].Result, &init); err != nil {
		t.Fatal(err)
	}
	if init.ProtocolVersion != "2025-03-26" || init.ServerInfo.Name != "easyGet-test" || init.ServerInfo.Version != "test-version" {
		t.Fatalf("unexpected initialize result: %+v", init)
	}
	var list struct {
		Tools []MCPTool `json:"tools"`
	}
	if err := json.Unmarshal(responses[1].Result, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "credentials_list" {
		t.Fatalf("unexpected tools/list: %+v", list)
	}
	var call struct {
		Content           []map[string]any `json:"content"`
		StructuredContent map[string]any   `json:"structuredContent"`
		IsError           bool             `json:"isError"`
	}
	if err := json.Unmarshal(responses[2].Result, &call); err != nil {
		t.Fatal(err)
	}
	if call.IsError || call.StructuredContent["ok"] != true || call.StructuredContent["secret_echoed"] != false {
		t.Fatalf("unexpected tools/call result: %+v", call)
	}
	if handler.calls != 1 || handler.lastName != "credentials_list" || string(handler.lastArgs) != `{"refresh":false}` {
		t.Fatalf("handler call mismatch: calls=%d name=%q args=%s", handler.calls, handler.lastName, handler.lastArgs)
	}
}

func TestServeMCPRejectsCallsBeforeInitializeAndUnknownMethods(t *testing.T) {
	handler := &mcpTestHandler{result: map[string]any{}}
	output, err := serveMCPForTest(t, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}\n", handler)
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32602 {
		t.Fatalf("pre-initialize response=%+v, want -32602", responses)
	}
	if handler.calls != 0 {
		t.Fatal("handler called before initialize")
	}

	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"test\",\"version\":\"0\"}}}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"resources/list\"}\n"
	output, err = serveMCPForTest(t, input, handler)
	if err != nil {
		t.Fatalf("ServeMCP unknown method: %v", err)
	}
	responses = decodeMCPResponses(t, output)
	if len(responses) != 2 || responses[1].Error == nil || responses[1].Error.Code != -32601 {
		t.Fatalf("unknown method responses=%+v, want -32601", responses)
	}
}

func TestServeMCPToolErrorIsMCPResultNotProtocolError(t *testing.T) {
	handler := &mcpTestHandler{
		tools:   []MCPTool{{Name: "credentials_list", InputSchema: map[string]any{"type": "object"}}},
		callErr: errors.New("approval denied; no secret included"),
	}
	input := "{\"jsonrpc\":\"2.0\",\"id\":\"init\",\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"test\",\"version\":\"0\"}}}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":\"call\",\"method\":\"tools/call\",\"params\":{\"name\":\"credentials_list\",\"arguments\":{}}}\n"
	output, err := serveMCPForTest(t, input, handler)
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 2 || responses[1].Error != nil {
		t.Fatalf("tool failure must remain a tools/call result, got %+v", responses[1])
	}
	var call struct {
		IsError bool             `json:"isError"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(responses[1].Result, &call); err != nil {
		t.Fatal(err)
	}
	if !call.IsError || len(call.Content) != 1 || !strings.Contains(call.Content[0]["text"].(string), "approval denied") {
		t.Fatalf("unexpected tool error result: %+v", call)
	}
}

func TestServeMCPRejectsMalformedInitializeUnknownToolAndNonObjectArguments(t *testing.T) {
	handler := &mcpTestHandler{
		tools:  []MCPTool{{Name: "credentials_list", InputSchema: map[string]any{"type": "object"}}},
		result: map[string]any{},
	}
	validInit := `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}` + "\n"
	for _, tc := range []struct {
		name  string
		input string
		want  int
	}{
		{"initialize missing params", `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n", -32602},
		{"initialize missing clientInfo", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}` + "\n", -32602},
		{"unknown tool", validInit + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"missing","arguments":{}}}` + "\n", -32602},
		{"arguments array", validInit + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"credentials_list","arguments":[]}}` + "\n", -32602},
		{"arguments null", validInit + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"credentials_list","arguments":null}}` + "\n", -32602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler.calls = 0
			output, err := serveMCPForTest(t, tc.input, handler)
			if err != nil {
				t.Fatalf("ServeMCP: %v", err)
			}
			responses := decodeMCPResponses(t, output)
			last := responses[len(responses)-1]
			if last.Error == nil || last.Error.Code != tc.want {
				t.Fatalf("response=%+v, want protocol error %d", last, tc.want)
			}
			if handler.calls != 0 {
				t.Fatalf("handler called for invalid tools/call: %d", handler.calls)
			}
		})
	}
}

func TestServeMCPRejectsMalformedAndOversizedMessages(t *testing.T) {
	handler := &mcpTestHandler{}
	output, err := serveMCPForTest(t, "{\n", handler)
	if err != nil {
		t.Fatalf("ServeMCP malformed: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32700 || string(responses[0].ID) != "null" {
		t.Fatalf("malformed responses=%+v, want parse error id null", responses)
	}

	oversized := strings.Repeat(" ", mcpMaxMessageBytes+1) + "\n"
	if _, err := serveMCPForTest(t, oversized, handler); err == nil {
		t.Fatal("oversized MCP message accepted")
	}
}

func TestServeMCPRejectsInvalidUTF8(t *testing.T) {
	line := []byte(`{"jsonrpc":"2.0","id":1,"method":"`)
	line = append(line, 0xff)
	line = append(line, []byte(`"}`+"\n")...)
	output, err := serveMCPForTest(t, string(line), &mcpTestHandler{})
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32700 {
		t.Fatalf("invalid UTF-8 responses=%+v, want parse error", responses)
	}
}

func TestServeMCPNotificationsDoNotProduceFrames(t *testing.T) {
	output, err := serveMCPForTest(t, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/cancelled\",\"params\":{\"requestId\":1}}\n", &mcpTestHandler{})
	if err != nil {
		t.Fatalf("ServeMCP: %v", err)
	}
	if output != "" {
		t.Fatalf("notification produced stdout frame %q", output)
	}
}

func TestServeMCPInvalidIDsAreNeverEchoedAndNullIsRejected(t *testing.T) {
	handler := &mcpTestHandler{}
	for name, line := range map[string]string{
		"object id": `{"jsonrpc":"2.0","id":{"api_key":"SENSITIVE_ID_TOKEN_999"},"method":"ping"}`,
		"array id":  `{"jsonrpc":"2.0","id":["SENSITIVE_ID_TOKEN_999"],"method":"ping"}`,
		"float id":  `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`,
		"bool id":   `{"jsonrpc":"2.0","id":true,"method":"ping"}`,
		"null id":   `{"jsonrpc":"2.0","id":null,"method":"ping"}`,
	} {
		t.Run(name, func(t *testing.T) {
			output, err := serveMCPForTest(t, line+"\n", handler)
			if err != nil {
				t.Fatalf("ServeMCP: %v", err)
			}
			if strings.Contains(output, "SENSITIVE_ID_TOKEN_999") {
				t.Fatalf("invalid id echoed to stdout: %q", output)
			}
			responses := decodeMCPResponses(t, output)
			if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32600 || string(responses[0].ID) != "null" {
				t.Fatalf("response=%+v, want -32600 with id null", responses)
			}
		})
	}

	output, err := serveMCPForTest(t, "{}\n", handler)
	if err != nil {
		t.Fatalf("ServeMCP empty object: %v", err)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32600 || string(responses[0].ID) != "null" {
		t.Fatalf("empty object response=%+v, want -32600 id null", responses)
	}
}

func TestServeMCPStrictEnvelopeRejectsCaseAndUnknownKeys(t *testing.T) {
	handler := &mcpTestHandler{}
	for name, tc := range map[string]struct {
		line   string
		wantID string
	}{
		"uppercase envelope keys": {`{"JSONRPC":"2.0","id":1,"method":"ping"}`, "1"},
		"unknown top-level key":   {`{"jsonrpc":"2.0","id":1,"method":"ping","unexpected":{"secret":"SENSITIVE_UNKNOWN_KEY"}}`, "1"},
		"uppercase id key":        {`{"jsonrpc":"2.0","ID":1,"method":"ping"}`, "null"},
	} {
		t.Run(name, func(t *testing.T) {
			output, err := serveMCPForTest(t, tc.line+"\n", handler)
			if err != nil {
				t.Fatalf("ServeMCP: %v", err)
			}
			if strings.Contains(output, "SENSITIVE_UNKNOWN_KEY") {
				t.Fatalf("unknown key payload echoed: %q", output)
			}
			responses := decodeMCPResponses(t, output)
			if len(responses) != 1 || responses[0].Error == nil || responses[0].Error.Code != -32600 || string(responses[0].ID) != tc.wantID {
				t.Fatalf("response=%+v, want -32600 id %s", responses, tc.wantID)
			}
		})
	}
}

func TestServeMCPStrictToolCallParamsRejectCaseUnknownKeysAndBadMeta(t *testing.T) {
	handler := &mcpTestHandler{
		tools:  []MCPTool{{Name: "credentials_list", InputSchema: map[string]any{"type": "object"}}},
		result: map[string]any{},
	}
	validInit := `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}` + "\n"
	for name, call := range map[string]string{
		"uppercase params": `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"NAME":"credentials_list","ARGUMENTS":{}}}`,
		"unknown param":    `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"credentials_list","arguments":{},"unexpected":"SENSITIVE_PARAM"}}`,
		"null meta":        `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"credentials_list","arguments":{},"_meta":null}}`,
		"array meta":       `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"credentials_list","arguments":{},"_meta":[]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			handler.calls = 0
			output, err := serveMCPForTest(t, validInit+call+"\n", handler)
			if err != nil {
				t.Fatalf("ServeMCP: %v", err)
			}
			if strings.Contains(output, "SENSITIVE_PARAM") {
				t.Fatalf("invalid param payload echoed: %q", output)
			}
			responses := decodeMCPResponses(t, output)
			last := responses[len(responses)-1]
			if last.Error == nil || last.Error.Code != -32602 {
				t.Fatalf("response=%+v, want -32602", last)
			}
			if handler.calls != 0 {
				t.Fatalf("handler called for invalid params: %d", handler.calls)
			}
		})
	}
}

func TestServeMCPDeepValidNonObjectDoesNotCrashOrHang(t *testing.T) {
	depth := 400000
	input := strings.Repeat("[", depth) + strings.Repeat("]", depth) + "\n"
	start := time.Now()
	output, err := serveMCPForTest(t, input, &mcpTestHandler{})
	if err != nil {
		t.Fatalf("ServeMCP deep non-object: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("deep non-object processing took too long: %v", elapsed)
	}
	responses := decodeMCPResponses(t, output)
	if len(responses) != 1 || responses[0].Error == nil || (responses[0].Error.Code != -32700 && responses[0].Error.Code != -32600) || string(responses[0].ID) != "null" {
		t.Fatalf("deep non-object response=%+v, want parse/invalid error id null", responses)
	}
}

func TestServeMCPCancellationAndDeadlineReturnPromptlyWithOpenInput(t *testing.T) {
	for name, tc := range map[string]struct {
		newCtx func() (context.Context, context.CancelFunc)
		wait   time.Duration
		want   error
	}{
		"canceled": {
			newCtx: func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			wait:   0,
			want:   context.Canceled,
		},
		"deadline exceeded": {
			newCtx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 30*time.Millisecond)
			},
			wait: 40 * time.Millisecond,
			want: context.DeadlineExceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			ctx, cancel := tc.newCtx()
			defer cancel()
			var out bytes.Buffer
			done := make(chan error, 1)
			go func() {
				done <- ServeMCP(ctx, reader, &out, &mcpTestHandler{}, "easyGet-test", "test-version")
			}()
			if tc.wait == 0 {
				cancel()
			} else {
				time.Sleep(tc.wait)
			}
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("ServeMCP err=%v, want %v", err, tc.want)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("ServeMCP did not return promptly after context cancellation/deadline")
			}
		})
	}
}
