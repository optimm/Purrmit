package mcp

import (
	"context"
	"io"
)

const modelsListTool = "openai.models.list"
const apiReadTool = "api.read"

// ServeModels serves model listings for the connected stdio client. The
// synchronous handler supplies an allowed result with model IDs or a terminal
// denial with a public reason. Close blocking streams on context cancellation.
// Managed sessions allow clients to probe server discovery before initializing.
func ServeModels(ctx context.Context, in io.Reader, out io.Writer, managed bool, handle func() Result) error {
	protocol := manualAgentProtocol
	if managed {
		protocol = managedAgentProtocol
	}
	return serveSingleAction(ctx, in, out, tool{
		Name:        modelsListTool,
		Description: "List available OpenAI model IDs.",
		InputSchema: objectSchema(nil),
	}, protocol, func([]string) bool { return true }, handle)
}

// ServeAPIRead serves one profile-bound read with no client-supplied parameters.
func ServeAPIRead(ctx context.Context, in io.Reader, out io.Writer, selectsField bool, handle func() Result) error {
	description := "Read the approved API endpoint and return the HTTP status code as a string."
	if selectsField {
		description += " On success, the second string is the selected JSON scalar value from the profile."
	}
	return serveSingleAction(ctx, in, out, tool{
		Name:        apiReadTool,
		Description: description,
		InputSchema: objectSchema(nil),
	}, managedAgentProtocol, func(data []string) bool {
		if len(data) == 0 {
			return false
		}
		status := data[0]
		if len(status) != 3 || status[0] < '1' || status[0] > '5' ||
			status[1] < '0' || status[1] > '9' || status[2] < '0' || status[2] > '9' {
			return false
		}
		if selectsField && status[0] == '2' {
			return len(data) == 2
		}
		return len(data) == 1
	}, handle)
}

func serveSingleAction(ctx context.Context, in io.Reader, out io.Writer, action tool, protocol sessionProtocol, validData func([]string) bool, handle func() Result) error {
	return serve(ctx, in, out, []tool{action}, protocol, func(req request) error {
		name, args, valid := parseToolParams(req.params)
		if !valid || name != action.Name || len(args) != 0 {
			return fail(out, req, invalidParams)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if handle == nil {
			return fail(out, req, internalError)
		}
		result := handle()
		if err := ctx.Err(); err != nil {
			return err
		}
		switch result.Decision {
		case "allowed":
			data, ok := result.Data.([]string)
			if !ok || !validData(data) {
				return fail(out, req, internalError)
			}
			if data == nil {
				data = []string{}
			}
			return writeToolResult(out, req, Result{Decision: "allowed", Data: data}, false)
		case "denied":
			if result.Reason == "" {
				return fail(out, req, internalError)
			}
			return writeToolResult(out, req, Result{Decision: "denied", Reason: result.Reason}, true)
		default:
			return fail(out, req, internalError)
		}
	})
}
