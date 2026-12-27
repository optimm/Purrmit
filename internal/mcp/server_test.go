package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const (
	initialize  = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"script","version":"1"}}}` + "\n"
	initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"
	handshake   = initialize + initialized
)

type testReply struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func replies(t *testing.T, out *bytes.Buffer) []testReply {
	t.Helper()
	if out.Len() == 0 {
		return nil
	}
	if out.Bytes()[out.Len()-1] != '\n' {
		t.Fatal("response lacked final newline")
	}
	var parsed []testReply
	for _, line := range bytes.Split(bytes.TrimSuffix(out.Bytes(), []byte("\n")), []byte("\n")) {
		var reply testReply
		if err := json.Unmarshal(line, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Version != "2.0" || (reply.Result == nil) == (reply.Error == nil) {
			t.Fatalf("invalid response envelope: %s", line)
		}
		parsed = append(parsed, reply)
	}
	return parsed
}

func rpc(id, method, params string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`+"\n", id, method, params)
}

func invoke(id, tool, arguments string) string {
	return rpc(id, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, tool, arguments))
}

func TestServeHandshakeAndReadTools(t *testing.T) {
	// The server offers its version when the client proposes another version.
	init := strings.Replace(initialize, ProtocolVersion, "2024-11-05", 1)
	input := init + rpc(`"ping.1"`, "ping", `{}`) + initialized + rpc("2", "tools/list", `{}`) +
		invoke("3", discoverTool, `{}`) + invoke("4", previewTool, `{}`) +
		invoke("5", callTool, `{"action":"github.pr.read","key":"Read_1.-"}`)
	scope := Scope{Role: prReader, Action: "github.pr.read", Children: []string{checkReader}}
	var calls []Call
	var out bytes.Buffer
	err := Serve(context.Background(), strings.NewReader(input), &out, scope, func(call Call) Result {
		calls = append(calls, call)
		return Result{Decision: "ok", Data: map[string]string{"summary": "line 1\nline 2"}}
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := []Call{{Name: discoverTool}, {Name: previewTool}, {Name: callTool, Action: scope.Action, Key: "Read_1.-"}}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %+v, want %+v", calls, wantCalls)
	}
	frames := replies(t, &out)
	if len(frames) != 6 {
		t.Fatalf("got %d replies, want 6", len(frames))
	}
	var info struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage
	}
	if err := json.Unmarshal(frames[0].Result, &info); err != nil || info.ProtocolVersion != ProtocolVersion || info.Capabilities["tools"] == nil {
		t.Fatalf("invalid initialize result: %s", frames[0].Result)
	}
	if string(frames[1].ID) != `"ping.1"` || string(frames[1].Result) != "{}" {
		t.Fatalf("unexpected ping reply: %+v", frames[1])
	}
	var list struct{ Tools []tool }
	if err := json.Unmarshal(frames[2].Result, &list); err != nil || len(list.Tools) != 3 {
		t.Fatalf("invalid list: %s", frames[2].Result)
	}
	for i, expected := range []string{discoverTool, previewTool, callTool} {
		if entry := list.Tools[i]; entry.Name != expected || entry.InputSchema["type"] != "object" || entry.InputSchema["additionalProperties"] != false {
			t.Fatalf("unexpected tool: %+v", entry)
		}
	}
	callSchema := string(frames[2].Result)
	if !strings.Contains(callSchema, `"enum":["github.pr.read"]`) || strings.Contains(callSchema, delegateTool) {
		t.Fatalf("unscoped read tools: %s", callSchema)
	}
	for _, frame := range frames[3:] {
		assertToolResult(t, frame, "ok", "", false)
	}
}

func TestCoordinatorProposalAndDelegate(t *testing.T) {
	scope := Scope{Role: coordinator, Action: "github.pr.read", Children: []string{prReader, checkReader}}
	input := handshake + rpc("2", "tools/list", `{}`) + invoke("3", delegateTool, `{"role":"pr-reader"}`) +
		invoke("4", previewTool, `{"checks":false,"duration_seconds":600,"cap":6}`) + invoke("5", discoverTool, `{}`)
	var calls []Call
	var out bytes.Buffer
	err := Serve(context.Background(), strings.NewReader(input), &out, scope, func(call Call) Result {
		calls = append(calls, call)
		if call.Name == previewTool {
			return Result{Decision: "needs_approval", Reason: "plan_changed", Data: map[string]int{"version": 2}}
		}
		return Result{Decision: "ok"}
	})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("Serve error = %v, want ErrDenied", err)
	}
	checks := false
	want := []Call{{Name: delegateTool, Role: prReader}, {Name: previewTool, Checks: &checks, DurationSeconds: 600, Cap: 6}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
	frames := replies(t, &out)
	if len(frames) != 4 {
		t.Fatalf("got %d replies, want 4", len(frames))
	}
	list := string(frames[1].Result)
	for _, part := range []string{`"enum":["pr-reader","check-reader"]`, `"maxProperties":0`, `"maximum":600`, `"required":["checks","duration_seconds","cap"]`} {
		if !strings.Contains(list, part) {
			t.Fatalf("schema is missing %s: %s", part, list)
		}
	}
	if strings.Contains(list, callTool) {
		t.Fatalf("coordinator exposed read tool: %s", list)
	}
	assertToolResult(t, frames[3], "needs_approval", "plan_changed", true)
}

func TestOutOfScopeStopsBeforeHandler(t *testing.T) {
	reader := Scope{Role: checkReader, Action: "github.checks.list", Children: []string{prReader}}
	coordinatorScope := Scope{Role: coordinator, Action: "github.pr.read", Children: []string{prReader}}
	tests := []struct {
		name  string
		scope Scope
		tool  string
		args  string
	}{
		{"reader delegates", reader, delegateTool, `{"role":"pr-reader"}`},
		{"reader proposes", reader, previewTool, `{"checks":true,"duration_seconds":1,"cap":1}`},
		{"reader switches action", reader, callTool, `{"action":"github.pr.read","key":"DO_NOT_REFLECT"}`},
		{"coordinator reads", coordinatorScope, callTool, `{"action":"github.pr.read","key":"key"}`},
		{"coordinator delegates outside scope", coordinatorScope, delegateTool, `{"role":"check-reader"}`},
		{"unrecognized role with action", Scope{Role: "other", Action: "github.pr.read"}, callTool, `{"action":"github.pr.read","key":"key"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := handshake + invoke("2", tc.tool, tc.args) + invoke("3", discoverTool, `{}`)
			var out bytes.Buffer
			err := Serve(context.Background(), strings.NewReader(input), &out, tc.scope, func(Call) Result {
				t.Fatal("out-of-scope call reached the handler")
				return Result{}
			})
			if !errors.Is(err, ErrDenied) || strings.Contains(out.String(), "DO_NOT_REFLECT") {
				t.Fatalf("unexpected denial: err=%v out=%s", err, out.String())
			}
			frames := replies(t, &out)
			if len(frames) != 2 {
				t.Fatalf("got %d responses, want 2", len(frames))
			}
			assertToolResult(t, frames[1], "denied", "out_of_scope", true)
		})
	}
}

func assertToolResult(t *testing.T, frame testReply, decision, reason string, isError bool) {
	t.Helper()
	var reply toolResponse
	var decoded Result
	if err := json.Unmarshal(frame.Result, &reply); err != nil || json.Unmarshal(reply.StructuredContent, &decoded) != nil ||
		len(reply.Content) != 1 || reply.Content[0].Type != "text" || reply.Content[0].Text != string(reply.StructuredContent) ||
		reply.IsError != isError || decoded.Decision != decision || decoded.Reason != reason {
		t.Fatalf("unexpected tool result: %s", frame.Result)
	}
}

func TestProtocolRejectsMalformedOrSpoofedMessages(t *testing.T) {
	tests := []struct {
		name, prefix, message string
	}{
		{"pre-init request", "", rpc("8", "tools/list", `{}`)},
		{"calls before notification", initialize, invoke("8", discoverTool, `{}`)},
		{"init notification", "", strings.Replace(initialize, `"id":1,`, "", 1)},
		{"missing init", "", initialized},
		{"duplicate init", handshake, strings.Replace(initialize, `"id":1`, `"id":8`, 1)},
		{"duplicate notification", handshake, initialized},
		{"initialized with ID", initialize, rpc("8", "notifications/initialized", `{}`)},
		{"unknown capability", "", strings.Replace(initialize, `"capabilities":{}`, `"capabilities":{"DO_NOT_REFLECT":{}}`, 1)},
		{"unknown client field", "", strings.Replace(initialize, `"name":"script"`, `"name":"script","role":"coordinator"`, 1)},
		{"noncontiguous lifecycle", "", strings.Replace(initialize, `"protocolVersion":"2025-11-25"`, `"version":"2025-11-25"`, 1)},
		{"unknown method", handshake, rpc("8", "DO_NOT_REFLECT", `{}`)},
		{"unknown tool", handshake, invoke("8", "DO_NOT_REFLECT", `{}`)},
		{"unknown notification", handshake, `{"jsonrpc":"2.0","method":"DO_NOT_REFLECT"}` + "\n"},
		{"response instead of request", handshake, `{"jsonrpc":"2.0","id":8,"result":{}}` + "\n"},
		{"batch", handshake, "[" + strings.TrimSpace(rpc("8", "tools/list", `{}`)) + "]\n"},
		{"trailing object", handshake, strings.TrimSpace(rpc("8", "ping", `{}`)) + " {}\n"},
		{"blank frame", handshake, "\n"},
		{"wrong JSON-RPC version", handshake, strings.Replace(rpc("8", "ping", `{}`), `"2.0"`, `"1.0"`, 1)},
		{"duplicate exact field", handshake, `{"jsonrpc":"2.0","id":8,"id":9,"method":"ping"}` + "\n"},
		{"duplicate escaped field", handshake, `{"jsonrpc":"2.0","id":8,"\u0069d":9,"method":"ping"}` + "\n"},
		{"duplicate request ID", handshake, rpc("1", "ping", `{}`)},
		{"duplicate numeric equivalent ID", handshake + rpc("0", "ping", `{}`), rpc("-0", "ping", `{}`)},
		{"duplicate string equivalent ID", handshake + rpc(`"abc"`, "ping", `{}`), rpc(`"\u0061bc"`, "ping", `{}`)},
		{"id null", handshake, rpc("null", "ping", `{}`)},
		{"id fractional", handshake, rpc("1.5", "ping", `{}`)},
		{"id outside exact range", handshake, rpc("9007199254740992", "ping", `{}`)},
		{"id invalid type", handshake, rpc(`{"DO_NOT_REFLECT":"x"}`, "ping", `{}`)},
		{"id invalid token", handshake, rpc(`" DO_NOT_REFLECT"`, "ping", `{}`)},
		{"spoof envelope", handshake, `{"jsonrpc":"2.0","id":8,"method":"ping","grant_id":"DO_NOT_REFLECT"}` + "\n"},
		{"spoof params", handshake, rpc("8", "tools/call", `{"name":"actions.discover","arguments":{},"role":"DO_NOT_REFLECT"}`)},
		{"spoof args", handshake, invoke("8", discoverTool, `{"repo":"DO_NOT_REFLECT"}`)},
		{"null params", handshake, rpc("8", "tools/call", `null`)},
		{"null args", handshake, invoke("8", discoverTool, `null`)},
		{"array args", handshake, invoke("8", discoverTool, `[]`)},
		{"duplicate action arg", handshake, invoke("8", callTool, `{"action":"github.pr.read","action":"DO_NOT_REFLECT","key":"a"}`)},
		{"wrong action key", handshake, invoke("8", callTool, `{"Action":"github.pr.read","key":"a"}`)},
		{"unsafe action key", handshake, invoke("8", callTool, `{"action":"github.pr.read","key":"../bad/path"}`)},
		{"unicode action key", handshake, invoke("8", callTool, `{"action":"github.pr.read","key":"aé"}`)},
		{"empty action key", handshake, invoke("8", callTool, `{"action":"github.pr.read","key":""}`)},
		{"long action key", handshake, invoke("8", callTool, `{"action":"github.pr.read","key":"`+strings.Repeat("a", 65)+`"}`)},
		{"partial preview", handshake, invoke("8", previewTool, `{"checks":true}`)},
		{"non-integer duration", handshake, invoke("8", previewTool, `{"checks":true,"duration_seconds":1.0,"cap":1}`)},
		{"negative duration", handshake, invoke("8", previewTool, `{"checks":true,"duration_seconds":-1,"cap":1}`)},
		{"long duration", handshake, invoke("8", previewTool, `{"checks":true,"duration_seconds":601,"cap":1}`)},
		{"high cap", handshake, invoke("8", previewTool, `{"checks":true,"duration_seconds":1,"cap":7}`)},
		{"zero cap", handshake, invoke("8", previewTool, `{"checks":true,"duration_seconds":1,"cap":0}`)},
		{"non-boolean checks", handshake, invoke("8", previewTool, `{"checks":"true","duration_seconds":1,"cap":1}`)},
		{"null checks", handshake, invoke("8", previewTool, `{"checks":null,"duration_seconds":1,"cap":1}`)},
		{"invalid UTF-8", handshake, strings.Replace(rpc("8", "ping", `{}`), "ping", string([]byte{0xff}), 1)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			input := tc.prefix + tc.message + invoke("9", discoverTool, `{}`)
			err := Serve(context.Background(), strings.NewReader(input), &out, Scope{Role: prReader, Action: "github.pr.read"}, func(Call) Result {
				t.Fatal("invalid message or following call reached the handler")
				return Result{}
			})
			if !errors.Is(err, ErrProtocol) || strings.Contains(out.String(), "DO_NOT_REFLECT") {
				t.Fatalf("Serve error = %v, output = %s", err, out.String())
			}
			for _, reply := range replies(t, &out) {
				if string(reply.ID) == "9" {
					t.Fatalf("reply after failure: %+v", reply)
				}
			}
		})
	}
}

func TestSessionBoundsAndTruncatedFrames(t *testing.T) {
	ping := strings.TrimSuffix(rpc("2", "ping", `{}`), "\n")
	exact := ping + strings.Repeat(" ", MaxRequestBytes-len(ping)-1) + "\n"
	var many strings.Builder
	many.WriteString(handshake)
	for id := 2; id < maxFrames; id++ {
		many.WriteString(rpc(fmt.Sprint(id), "ping", `{}`))
	}
	tests := []struct {
		name, input string
		wantError   error
		count       int
	}{
		{"no handshake", "", ErrProtocol, 0},
		{"init without notification", initialize, ErrProtocol, 1},
		{"clean handshake", handshake, nil, 1},
		{"unterminated frame", handshake + ping, ErrProtocol, 1},
		{"exact frame size", handshake + exact, nil, 2},
		{"oversized frame", handshake + " " + exact, ErrProtocol, 1},
		{"exact message limit", many.String(), nil, maxFrames - 1},
		{"too many messages", many.String() + rpc(fmt.Sprint(maxFrames), "ping", `{}`), ErrProtocol, maxFrames - 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := Serve(context.Background(), strings.NewReader(tc.input), &out, Scope{}, nil)
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("Serve error = %v, want %v", err, tc.wantError)
			}
			if count := len(replies(t, &out)); count != tc.count {
				t.Fatalf("got %d responses, want %d", count, tc.count)
			}
		})
	}
}

func TestNonOKHandlerStopsWithoutAnotherCall(t *testing.T) {
	for _, decision := range []string{"denied", "in_progress", "unknown"} {
		t.Run(decision, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			input := handshake + invoke("2", discoverTool, `{}`) + invoke("3", previewTool, `{}`)
			err := Serve(context.Background(), strings.NewReader(input), &out, Scope{}, func(Call) Result {
				calls++
				return Result{Decision: decision, Reason: "fixed_reason"}
			})
			if !errors.Is(err, ErrDenied) || calls != 1 {
				t.Fatalf("Serve error = %v, calls = %d", err, calls)
			}
			frames := replies(t, &out)
			if len(frames) != 2 {
				t.Fatalf("got %d replies, want 2", len(frames))
			}
			assertToolResult(t, frames[1], decision, "fixed_reason", true)
		})
	}
}

func TestResultLimitsAndCancellation(t *testing.T) {
	tests := []struct {
		name, decision string
		data           any
		cancel         bool
		wantError      error
	}{
		{"invalid decision", "DO_NOT_REFLECT", "DO_NOT_REFLECT", false, ErrProtocol},
		{"unencodable response", "ok", map[string]any{"DO_NOT_REFLECT": make(chan int)}, false, ErrProtocol},
		{"oversized duplicated response", "ok", strings.Repeat("DO_NOT_REFLECT", MaxResponseBytes/20), false, ErrProtocol},
		{"cancelled handler", "ok", "DO_NOT_REFLECT", true, context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			input := handshake + invoke("2", discoverTool, `{}`)
			err := Serve(ctx, strings.NewReader(input), &out, Scope{}, func(Call) Result {
				if tc.cancel {
					cancel()
				}
				return Result{Decision: tc.decision, Data: tc.data}
			})
			if !errors.Is(err, tc.wantError) || strings.Contains(out.String()+err.Error(), "DO_NOT_REFLECT") || out.Len() > MaxResponseBytes {
				t.Fatalf("Serve error = %v, response size = %d", err, out.Len())
			}
		})
	}
}
