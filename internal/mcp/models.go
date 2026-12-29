package mcp

import (
	"context"
	"io"
)

const modelsListTool = "openai.models.list"

// ServeModels serves model listings for the connected stdio client. The
// synchronous handler supplies an allowed result with model IDs or a terminal
// denial with a public reason. Close blocking streams on context cancellation.
func ServeModels(ctx context.Context, in io.Reader, out io.Writer, handle func() Result) error {
	tools := []tool{{
		Name:        modelsListTool,
		Description: "List available OpenAI model IDs.",
		InputSchema: objectSchema(nil),
	}}
	return serve(ctx, in, out, tools, true, func(req request) error {
		name, args, valid := parseToolParams(req.params)
		if !valid || name != modelsListTool || len(args) != 0 {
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
			ids, ok := result.Data.([]string)
			if !ok {
				return fail(out, req, internalError)
			}
			if ids == nil {
				ids = []string{}
			}
			return writeToolResult(out, req, Result{Decision: "allowed", Data: ids}, false)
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
