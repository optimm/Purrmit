package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestServeModelsHandshakeDiscoveryAndCalls(t *testing.T) {
	init := rpc("1", "initialize", `{"protocolVersion":"2025-11-25","capabilities":{"roots":{"listChanged":true}},"clientInfo":{"name":"host","version":"1","title":"Host"},"_meta":{"trace":"DO_NOT_REFLECT"}}`)
	input := init + initialized + rpc("2", "tools/list", `{"_meta":{"trace":"DO_NOT_REFLECT"}}`) +
		rpc("3", "tools/call", `{"name":"openai.models.list","_meta":{"trace":"DO_NOT_REFLECT"}}`) +
		invoke("4", modelsListTool, `{}`)
	var out bytes.Buffer
	calls := 0
	err := ServeModels(context.Background(), strings.NewReader(input), &out, func() Result {
		calls++
		return Result{Decision: "allowed", Data: []string{"fixture-model"}}
	})
	if err != nil || calls != 2 || strings.Contains(out.String(), "DO_NOT_REFLECT") {
		t.Fatalf("ServeModels error = %v, calls = %d, output = %s", err, calls, &out)
	}
	frames := replies(t, &out)
	if len(frames) != 4 {
		t.Fatalf("got %d replies, want 4", len(frames))
	}
	var info struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage
	}
	if err := json.Unmarshal(frames[0].Result, &info); err != nil || info.ProtocolVersion != ProtocolVersion ||
		len(info.Capabilities) != 1 || string(info.Capabilities["tools"]) != "{}" {
		t.Fatalf("invalid initialize result: %s", frames[0].Result)
	}
	var list struct{ Tools []tool }
	if err := json.Unmarshal(frames[1].Result, &list); err != nil || len(list.Tools) != 1 ||
		list.Tools[0].Name != modelsListTool || !reflect.DeepEqual(list.Tools[0].InputSchema, objectSchema(nil)) {
		t.Fatalf("invalid list: %s", frames[1].Result)
	}
	for _, frame := range frames[2:] {
		assertToolResult(t, frame, "allowed", "", false)
		var reply toolResponse
		if err := json.Unmarshal(frame.Result, &reply); err != nil ||
			string(reply.StructuredContent) != `{"decision":"allowed","data":["fixture-model"]}` {
			t.Fatalf("unexpected model projection: %s", frame.Result)
		}
	}
}

func TestServeModelsRejectsInvalidCalls(t *testing.T) {
	tests := []struct{ name, params string }{
		{"other tool", `{"name":"actions.call","arguments":{}}`},
		{"identity argument", `{"name":"openai.models.list","arguments":{"agent":"DO_NOT_REFLECT"}}`},
		{"grant parameter", `{"name":"openai.models.list","grant":"DO_NOT_REFLECT"}`},
		{"URL argument", `{"name":"openai.models.list","arguments":{"url":"DO_NOT_REFLECT"}}`},
		{"null arguments", `{"name":"openai.models.list","arguments":null}`},
		{"array arguments", `{"name":"openai.models.list","arguments":[]}`},
		{"duplicate arguments", `{"name":"openai.models.list","arguments":{},"arguments":{}}`},
		{"nonobject metadata", `{"name":"openai.models.list","_meta":"DO_NOT_REFLECT"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := handshake + rpc("2", "tools/call", tc.params) + invoke("3", modelsListTool, `{}`)
			var out bytes.Buffer
			err := ServeModels(context.Background(), strings.NewReader(input), &out, func() Result {
				t.Fatal("invalid or subsequent request reached the handler")
				return Result{}
			})
			frames := replies(t, &out)
			if !errors.Is(err, ErrProtocol) || len(frames) != 2 ||
				frames[1].Error == nil || frames[1].Error.Code != invalidParams.Code || strings.Contains(out.String(), "DO_NOT_REFLECT") {
				t.Fatalf("ServeModels error = %v, output = %s", err, &out)
			}
		})
	}
}

func TestServeModelsStopsOnReplayOrDenial(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		result Result
		want   error
	}{
		{"replay", invoke(`"call-2"`, modelsListTool, `{}`) + invoke(`"call-\u0032"`, modelsListTool, `{}`),
			Result{Decision: "allowed", Data: []string(nil)}, ErrProtocol},
		{"denial", invoke("2", modelsListTool, `{}`) + invoke("3", modelsListTool, `{}`),
			Result{Decision: "denied", Reason: "expired", Data: "DO_NOT_REFLECT"}, ErrDenied},
		{"invalid result", invoke("2", modelsListTool, `{}`) + invoke("3", modelsListTool, `{}`),
			Result{Decision: "allowed", Data: "DO_NOT_REFLECT"}, ErrProtocol},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			calls := 0
			err := ServeModels(context.Background(), strings.NewReader(handshake+tc.input), &out, func() Result {
				calls++
				return tc.result
			})
			if !errors.Is(err, tc.want) || calls != 1 || strings.Contains(out.String(), "DO_NOT_REFLECT") {
				t.Fatalf("ServeModels error = %v, calls = %d, output = %s", err, calls, &out)
			}
			frames := replies(t, &out)
			switch tc.name {
			case "replay":
				if len(frames) != 3 || frames[2].Error == nil || frames[2].Error.Code != invalidRequest.Code {
					t.Fatalf("unexpected replay response: %s", &out)
				}
				assertToolResult(t, frames[1], "allowed", "", false)
				if !strings.Contains(string(frames[1].Result), `"data":[]`) {
					t.Fatalf("missing empty ID list: %s", frames[1].Result)
				}
			case "denial":
				if len(frames) != 2 {
					t.Fatalf("unexpected denial response: %s", &out)
				}
				assertToolResult(t, frames[1], "denied", "expired", true)
			case "invalid result":
				if len(frames) != 2 || frames[1].Error == nil || frames[1].Error.Code != internalError.Code {
					t.Fatalf("unexpected internal error response: %s", &out)
				}
			}
		})
	}
}

func TestServeAPIReadDiscoveryAndProjection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		selectsField bool
		data         []string
		want         string
	}{
		{"status only", false, []string{"200"}, `["200"]`},
		{"selected field", true, []string{"200", "ready"}, `["200","ready"]`},
		{"non-success status", true, []string{"503"}, `["503"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := handshake + rpc("2", "tools/list", `{}`) + invoke("3", apiReadTool, `{}`)
			var out bytes.Buffer
			calls := 0
			err := ServeAPIRead(context.Background(), strings.NewReader(input), &out, tc.selectsField, func() Result {
				calls++
				return Result{Decision: "allowed", Data: tc.data}
			})
			frames := replies(t, &out)
			if err != nil || calls != 1 || len(frames) != 3 {
				t.Fatalf("ServeAPIRead error = %v, calls = %d, output = %s", err, calls, &out)
			}
			var list struct{ Tools []tool }
			if err := json.Unmarshal(frames[1].Result, &list); err != nil || len(list.Tools) != 1 ||
				list.Tools[0].Name != apiReadTool || !reflect.DeepEqual(list.Tools[0].InputSchema, objectSchema(nil)) ||
				!strings.Contains(list.Tools[0].Description, "HTTP status code") ||
				strings.Contains(list.Tools[0].Description, "selected JSON scalar") != tc.selectsField {
				t.Fatalf("unexpected tool discovery: %s", frames[1].Result)
			}
			var reply toolResponse
			if err := json.Unmarshal(frames[2].Result, &reply); err != nil ||
				string(reply.StructuredContent) != `{"decision":"allowed","data":`+tc.want+`}` {
				t.Fatalf("unexpected API projection: %s", frames[2].Result)
			}
		})
	}
}

func TestServeAPIReadRejectsOverridesAndUnexpectedResults(t *testing.T) {
	for _, input := range []string{
		invoke("2", modelsListTool, `{}`),
		invoke("2", apiReadTool, `{"method":"DO_NOT_REFLECT"}`),
		invoke("2", apiReadTool, `{"url":"DO_NOT_REFLECT"}`),
		invoke("2", apiReadTool, `{"field":"DO_NOT_REFLECT"}`),
		invoke("2", apiReadTool, `{"credential":"DO_NOT_REFLECT"}`),
	} {
		var out bytes.Buffer
		err := ServeAPIRead(context.Background(), strings.NewReader(handshake+input+invoke("3", apiReadTool, `{}`)), &out, true, func() Result {
			t.Fatal("invalid or subsequent request reached the handler")
			return Result{}
		})
		frames := replies(t, &out)
		if !errors.Is(err, ErrProtocol) || len(frames) != 2 || frames[1].Error == nil ||
			frames[1].Error.Code != invalidParams.Code || strings.Contains(out.String(), "DO_NOT_REFLECT") {
			t.Fatalf("unexpected reply to invalid request: %v, %s", err, &out)
		}
	}
	for _, data := range [][]string{{"DO_NOT_REFLECT"}, {"200"}, {"503", "DO_NOT_REFLECT"}} {
		var out bytes.Buffer
		err := ServeAPIRead(context.Background(), strings.NewReader(handshake+invoke("2", apiReadTool, `{}`)), &out, true, func() Result {
			return Result{Decision: "allowed", Data: data}
		})
		frames := replies(t, &out)
		if !errors.Is(err, ErrProtocol) || len(frames) != 2 || frames[1].Error == nil ||
			frames[1].Error.Code != internalError.Code || strings.Contains(out.String(), "DO_NOT_REFLECT") {
			t.Fatalf("unexpected reply to invalid result: %v, %s", err, &out)
		}
	}
}
