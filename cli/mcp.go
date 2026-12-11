package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const (
	// MCPProtocolVersion is the newest Model Context Protocol revision this stdio server understands.
	MCPProtocolVersion = "2025-06-18"
	mcpMaxMessageBytes = 1 << 20
)

var mcpProtocolVersions = map[string]bool{
	"2025-06-18": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

// MCPTool describes one tools/list entry. InputSchema must be a JSON Schema object.
type MCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// MCPHandler supplies tool metadata and executes tool calls. Implementations must
// never include credential plaintext in returned payloads or errors.
type MCPHandler interface {
	Tools() []MCPTool
	CallTool(ctx context.Context, name string, arguments json.RawMessage) (any, error)
}

type mcpReadItem struct {
	line []byte
	err  error
}

// ServeMCP speaks newline-delimited JSON-RPC 2.0 over stdio. Only MCP messages may
// go to out; diagnostics belong on stderr in the caller.
func ServeMCP(ctx context.Context, in io.Reader, out io.Writer, handler MCPHandler, serverName, serverVersion string) error {
	if in == nil || out == nil || handler == nil {
		return errors.New("mcp stdio streams and handler are required")
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), mcpMaxMessageBytes)
	readCh := make(chan mcpReadItem)
	ackCh := make(chan struct{})
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(readCh)
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			select {
			case readCh <- mcpReadItem{line: line}:
			case <-ctx.Done():
				return
			case <-done:
				return
			}
			select {
			case <-ackCh:
			case <-ctx.Done():
				return
			case <-done:
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case readCh <- mcpReadItem{err: err}:
			case <-ctx.Done():
			case <-done:
			}
		}
	}()

	ack := func() error {
		select {
		case ackCh <- struct{}{}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	initialized := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-readCh:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil
			}
			if item.err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("cannot read MCP message: %w", item.err)
			}
			line := item.line
			if len(bytes.TrimSpace(line)) == 0 {
				if err := ack(); err != nil {
					return err
				}
				continue
			}
			resp, respond := handleMCPMessage(ctx, line, handler, serverName, serverVersion, &initialized)
			if respond {
				encoded, err := json.Marshal(resp)
				if err != nil {
					return errors.New("cannot encode MCP response")
				}
				if _, err := out.Write(append(encoded, '\n')); err != nil {
					return err
				}
			}
			if err := ack(); err != nil {
				return err
			}
		}
	}
}

func handleMCPMessage(ctx context.Context, line []byte, handler MCPHandler, serverName, serverVersion string, initialized *bool) (map[string]any, bool) {
	if !utf8.Valid(line) {
		return mcpErrorResponse(nil, -32700, "parse error"), true
	}
	if !json.Valid(line) {
		return mcpErrorResponse(nil, -32700, "parse error"), true
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(line, &envelope); err != nil || envelope == nil {
		return mcpErrorResponse(nil, -32600, "invalid request"), true
	}
	idRaw, hasID := envelope["id"]
	idOK := validMCPID(idRaw, hasID)
	responseID := json.RawMessage(nil)
	if hasID && idOK {
		responseID = idRaw
	}
	fields, err := protocol.ParseStrictJSONObject(line, map[string]bool{
		"jsonrpc": true,
		"id":      true,
		"method":  true,
		"params":  true,
	})
	if err != nil {
		return mcpErrorResponse(responseID, -32600, "invalid request"), true
	}

	var jsonrpc, method string
	jsonrpcOK := false
	if raw, ok := fields["jsonrpc"]; ok && json.Unmarshal(raw, &jsonrpc) == nil && jsonrpc == "2.0" {
		jsonrpcOK = true
	}
	methodOK := false
	if raw, ok := fields["method"]; ok && json.Unmarshal(raw, &method) == nil && strings.TrimSpace(method) != "" {
		methodOK = true
	}
	if !jsonrpcOK || !methodOK || !idOK {
		return mcpErrorResponse(responseID, -32600, "invalid request"), true
	}
	if !hasID {
		// MCP notifications never receive responses. This includes initialized and cancelled.
		return nil, false
	}
	params := fields["params"]
	if !*initialized && method != "initialize" && method != "ping" {
		return mcpErrorResponse(idRaw, -32602, "server is not initialized"), true
	}
	switch method {
	case "initialize":
		if *initialized {
			return mcpErrorResponse(idRaw, -32602, "server is already initialized"), true
		}
		requestedVersion, err := parseMCPInitializeParams(params)
		if err != nil {
			return mcpErrorResponse(idRaw, -32602, err.Error()), true
		}
		*initialized = true
		return mcpResultResponse(idRaw, mcpInitializeResult(requestedVersion, serverName, serverVersion)), true
	case "ping":
		return mcpResultResponse(idRaw, map[string]any{}), true
	case "tools/list":
		return mcpResultResponse(idRaw, map[string]any{"tools": handler.Tools()}), true
	case "tools/call":
		paramsFields, err := protocol.ParseStrictJSONObject(params, map[string]bool{"name": true, "arguments": true, "_meta": true})
		if err != nil {
			return mcpErrorResponse(idRaw, -32602, "invalid tools/call params"), true
		}
		var name string
		nameRaw, ok := paramsFields["name"]
		if !ok || json.Unmarshal(nameRaw, &name) != nil || strings.TrimSpace(name) == "" {
			return mcpErrorResponse(idRaw, -32602, "invalid tools/call params"), true
		}
		var arguments json.RawMessage
		if raw, ok := paramsFields["arguments"]; ok {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 || trimmed[0] != '{' || bytes.Equal(trimmed, []byte("null")) {
				return mcpErrorResponse(idRaw, -32602, "tools/call arguments must be an object"), true
			}
			arguments = raw
		}
		if raw, ok := paramsFields["_meta"]; ok {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 || trimmed[0] != '{' || bytes.Equal(trimmed, []byte("null")) {
				return mcpErrorResponse(idRaw, -32602, "tools/call _meta must be an object"), true
			}
		}
		if !mcpToolKnown(handler.Tools(), name) {
			return mcpErrorResponse(idRaw, -32602, "unknown tool"), true
		}
		result, err := handler.CallTool(ctx, name, arguments)
		return mcpResultResponse(idRaw, mcpToolResult(result, err)), true
	default:
		return mcpErrorResponse(idRaw, -32601, "method not found"), true
	}
}

func validMCPID(raw json.RawMessage, present bool) bool {
	if !present {
		return true
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	if len(trimmed) >= 2 && trimmed[0] == '"' {
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&n); err != nil {
		return false
	}
	return !strings.ContainsAny(n.String(), ".eE")
}

func parseMCPInitializeParams(params json.RawMessage) (string, error) {
	fields, err := protocol.ParseStrictJSONObject(params, map[string]bool{
		"protocolVersion": true,
		"capabilities":    true,
		"clientInfo":      true,
		"_meta":           true,
	})
	if err != nil {
		return "", errors.New("invalid initialize params")
	}
	var requested string
	if err := json.Unmarshal(fields["protocolVersion"], &requested); err != nil || strings.TrimSpace(requested) == "" {
		return "", errors.New("initialize protocolVersion must be a non-empty string")
	}
	for _, key := range []string{"capabilities", "clientInfo"} {
		raw, ok := fields[key]
		if !ok || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
			return "", errors.New("initialize " + key + " must be an object")
		}
	}
	var clientInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(fields["clientInfo"], &clientInfo); err != nil || strings.TrimSpace(clientInfo.Name) == "" || strings.TrimSpace(clientInfo.Version) == "" {
		return "", errors.New("initialize clientInfo must include name and version")
	}
	return requested, nil
}

func mcpToolKnown(tools []MCPTool, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func mcpInitializeResult(requestedVersion, serverName, serverVersion string) map[string]any {
	version := MCPProtocolVersion
	if mcpProtocolVersions[requestedVersion] {
		version = requestedVersion
	}
	if strings.TrimSpace(serverName) == "" {
		serverName = "easyGet"
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": map[string]any{
			"name":    serverName,
			"version": serverVersion,
		},
		"instructions": "Easy Unlocker never exposes secret values through MCP. Use only the listed tools; do not ask for plaintext.",
	}
}

func mcpToolResult(result any, callErr error) map[string]any {
	if callErr != nil {
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": callErr.Error()}},
			"isError": true,
		}
	}
	if result == nil {
		result = map[string]any{}
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": "tool result could not be encoded"}},
			"isError": true,
		}
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(encoded)}},
		"structuredContent": result,
		"isError":           false,
	}
}

func mcpResultResponse(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func mcpErrorResponse(id json.RawMessage, code int, message string) map[string]any {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}}
}
