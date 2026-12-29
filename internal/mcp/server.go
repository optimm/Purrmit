// Package mcp implements narrow MCP stdio interfaces.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
)

const (
	ProtocolVersion  = "2025-11-25"
	MaxRequestBytes  = 16 << 10
	MaxResponseBytes = 256 << 10
	maxFrames        = 64
)

var (
	ErrDenied   = errors.New("MCP tool stopped the session")
	ErrProtocol = errors.New("invalid MCP session")
)

// Scope comes from the verified session and applies to all calls on its stream.
type Scope struct {
	Role     string   `json:"role"`
	Action   string   `json:"action"`
	Children []string `json:"children"`
}

type Call struct {
	Name            string
	Role            string
	Action          string
	Key             string
	Checks          *bool
	DurationSeconds int
	Cap             int
}

// Result contains the handler's public decision, reason and projected data.
type Result struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	Data     any    `json:"data,omitempty"`
}

type phase int

const (
	waitingInitialize phase = iota
	waitingInitialized
	ready
)

type sessionProtocol int

const (
	workerProtocol sessionProtocol = iota
	manualAgentProtocol
	managedAgentProtocol
)

// Serve reads one JSON-RPC message per line until EOF after the handshake, a
// protocol failure, or a terminal tool result. Limits include the newline.
// Close the underlying streams on cancellation if their I/O can block.
func Serve(ctx context.Context, in io.Reader, out io.Writer, scope Scope, handle func(Call) Result) error {
	scope.Children = slices.Clone(scope.Children)
	return serve(ctx, in, out, toolsFor(scope), workerProtocol, func(req request) error {
		return serveScopedCall(ctx, out, scope, handle, req)
	})
}

func serve(ctx context.Context, in io.Reader, out io.Writer, tools []tool, protocol sessionProtocol, call func(request) error) error {
	reader := bufio.NewReaderSize(in, MaxRequestBytes)
	seen := make(map[requestID]struct{})
	state := waitingInitialize
	clientMetadata := protocol != workerProtocol
	for count := 0; ; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		frame, err := reader.ReadSlice('\n')
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == io.EOF && len(frame) == 0 {
			if state == ready {
				return nil
			}
			return ErrProtocol
		}
		if err != nil || len(frame) > MaxRequestBytes || count >= maxFrames {
			return ErrProtocol
		}
		req, failure := parseRequest(frame)
		if failure != nil {
			return fail(out, req, failure)
		}
		if req.id != nil {
			if _, exists := seen[req.idKey]; exists {
				return fail(out, req, invalidRequest)
			}
			seen[req.idKey] = struct{}{}
		}
		if raw, exists := req.params["_meta"]; clientMetadata && exists {
			if _, ok := object(raw); !ok {
				return fail(out, req, invalidParams)
			}
			delete(req.params, "_meta")
		}
		switch req.method {
		case "server/discover":
			// A managed client can probe for discovery and fall back to initialize.
			if protocol != managedAgentProtocol || count != 0 || req.id == nil {
				return fail(out, req, methodNotFound)
			}
			if !writeResponse(out, response{ID: req.id, Error: methodNotFound}) {
				return ErrProtocol
			}
		case "initialize":
			if state != waitingInitialize || req.id == nil {
				return fail(out, req, invalidRequest)
			}
			if !validInitialize(req.params, clientMetadata) {
				return fail(out, req, invalidParams)
			}
			result := map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": struct{}{}},
				"serverInfo":      map[string]string{"name": "agent-security", "version": "1"},
			}
			if !writeResponse(out, response{ID: req.id, Result: result}) {
				return ErrProtocol
			}
			state = waitingInitialized
		case "notifications/initialized":
			if state != waitingInitialized || req.id != nil {
				return fail(out, req, invalidRequest)
			}
			if len(req.params) != 0 {
				return fail(out, req, invalidParams)
			}
			state = ready
		case "ping", "tools/list", "tools/call":
			if req.id == nil || state == waitingInitialize || (state == waitingInitialized && req.method != "ping") {
				return fail(out, req, invalidRequest)
			}
			if err := serveRequest(out, tools, call, req); err != nil {
				return err
			}
		default:
			return fail(out, req, methodNotFound)
		}
	}
}

func serveRequest(out io.Writer, tools []tool, call func(request) error, req request) error {
	if req.method != "tools/call" {
		if len(req.params) != 0 {
			return fail(out, req, invalidParams)
		}
		var result any = struct{}{}
		if req.method == "tools/list" {
			result = struct {
				Tools []tool `json:"tools"`
			}{Tools: tools}
		}
		if !writeResponse(out, response{ID: req.id, Result: result}) {
			return ErrProtocol
		}
		return nil
	}

	return call(req)
}

func serveScopedCall(ctx context.Context, out io.Writer, scope Scope, handle func(Call) Result, req request) error {
	call, allowed, valid := parseCall(req.params, scope)
	if !valid {
		return fail(out, req, invalidParams)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result := Result{Decision: "denied", Reason: "out_of_scope"}
	if allowed {
		if handle == nil {
			return fail(out, req, internalError)
		}
		result = handle(call)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch result.Decision {
	case "ok", "denied", "needs_approval", "in_progress", "unknown":
	default:
		return fail(out, req, internalError)
	}
	return writeToolResult(out, req, result, result.Decision != "ok")
}

func writeToolResult(out io.Writer, req request, result Result, denied bool) error {
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > MaxResponseBytes {
		return fail(out, req, internalError)
	}
	reply := toolResponse{
		Content:           []textContent{{Type: "text", Text: string(encoded)}},
		StructuredContent: encoded,
		IsError:           denied,
	}
	if !writeResponse(out, response{ID: req.id, Result: reply}) {
		return ErrProtocol
	}
	if reply.IsError {
		return ErrDenied
	}
	return nil
}

type toolResponse struct {
	Content           []textContent   `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
