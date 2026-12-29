package mcp

import (
	"encoding/json"
	"slices"
)

const (
	discoverTool = "actions.discover"
	previewTool  = "plans.preview"
	delegateTool = "grants.delegate"
	callTool     = "actions.call"

	coordinator = "coordinator"
	prReader    = "pr-reader"
	checkReader = "check-reader"

	maxDurationSeconds = 600
	maxCap             = 6
	maxTokenLength     = 64
)

type tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema schema `json:"inputSchema"`
}

type schema map[string]any

func toolsFor(scope Scope) []tool {
	preview := objectSchema(nil)
	if scope.Role == coordinator {
		preview = objectSchema(schema{
			"checks":           schema{"type": "boolean"},
			"duration_seconds": schema{"type": "integer", "minimum": 1, "maximum": maxDurationSeconds},
			"cap":              schema{"type": "integer", "minimum": 1, "maximum": maxCap},
		})
		preview["oneOf"] = []schema{
			{"maxProperties": 0},
			{"required": []string{"checks", "duration_seconds", "cap"}},
		}
	}
	tools := []tool{
		{Name: discoverTool, Description: "Discover actions in the current scope.", InputSchema: objectSchema(nil)},
		{Name: previewTool, Description: "View the current plan or propose an updated plan within policy.", InputSchema: preview},
	}
	if scope.Role == coordinator && len(scope.Children) != 0 {
		tools = append(tools, tool{
			Name:        delegateTool,
			Description: "Delegate to an approved child role.",
			InputSchema: objectSchema(schema{"role": schema{"type": "string", "enum": scope.Children}}, "role"),
		})
	}
	if hasAction(scope) {
		tools = append(tools, tool{
			Name:        callTool,
			Description: "Call the current read action with an idempotency key.",
			InputSchema: objectSchema(schema{
				"action": schema{"type": "string", "enum": []string{scope.Action}},
				"key": schema{
					"type": "string", "minLength": 1, "maxLength": maxTokenLength,
					"pattern": "^[A-Za-z0-9._-]+$",
				},
			}, "action", "key"),
		})
	}
	return tools
}

func objectSchema(properties schema, required ...string) schema {
	result := schema{"type": "object", "additionalProperties": false}
	if len(properties) != 0 {
		result["properties"] = properties
	}
	if len(required) != 0 {
		result["required"] = required
	}
	return result
}

func hasAction(scope Scope) bool {
	return (scope.Role == prReader || scope.Role == checkReader) && safeToken(scope.Action)
}

// parseCall distinguishes invalid arguments from a well-formed call outside the session scope.
func parseCall(params map[string]json.RawMessage, scope Scope) (call Call, allowed bool, valid bool) {
	name, args, ok := parseToolParams(params)
	if !ok {
		return call, false, false
	}
	call.Name = name
	switch call.Name {
	case discoverTool:
		return call, true, len(args) == 0
	case previewTool:
		if len(args) == 0 {
			return call, true, true
		}
		var checks bool
		if len(args) != 3 || json.Unmarshal(args["checks"], &checks) != nil ||
			!readInt(args["duration_seconds"], &call.DurationSeconds, maxDurationSeconds) ||
			!readInt(args["cap"], &call.Cap, maxCap) {
			return call, false, false
		}
		call.Checks = &checks
		return call, scope.Role == coordinator, true
	case delegateTool:
		if len(args) != 1 || !readToken(args["role"], &call.Role) {
			return call, false, false
		}
		return call, scope.Role == coordinator && slices.Contains(scope.Children, call.Role), true
	case callTool:
		if len(args) != 2 || !readToken(args["action"], &call.Action) || !readToken(args["key"], &call.Key) {
			return call, false, false
		}
		return call, hasAction(scope) && call.Action == scope.Action, true
	default:
		return call, false, false
	}
}

func parseToolParams(params map[string]json.RawMessage) (name string, args map[string]json.RawMessage, ok bool) {
	if json.Unmarshal(params["name"], &name) != nil {
		return "", nil, false
	}
	arg, provided := params["arguments"]
	if !provided {
		return name, nil, len(params) == 1
	}
	if len(params) != 2 {
		return "", nil, false
	}
	args, ok = object(arg)
	return name, args, ok
}

func readInt(raw json.RawMessage, value *int, max int) bool {
	return json.Unmarshal(raw, value) == nil && *value >= 1 && *value <= max
}

func readToken(raw json.RawMessage, value *string) bool {
	return json.Unmarshal(raw, value) == nil && safeToken(*value)
}

func safeToken(value string) bool {
	if len(value) == 0 || len(value) > maxTokenLength {
		return false
	}
	for _, c := range value {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}
