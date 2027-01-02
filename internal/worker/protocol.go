package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/optimm/Purrmit/internal/mcp"
	"github.com/optimm/Purrmit/internal/plan"
)

const jsonRPCVersion = "2.0"

var (
	errRequest  = errors.New("cannot send worker MCP request")
	errResponse = errors.New("invalid worker MCP response")
	errDecision = errors.New("broker stopped the scripted MCP workload")
)

type rpcRequest struct {
	Version string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	Version string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type toolParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments"`
}

type discovery struct {
	Role     string   `json:"role"`
	Action   string   `json:"action"`
	Children []string `json:"children"`
}

type planView struct {
	Role     string    `json:"role"`
	Repo     string    `json:"repo"`
	PR       int       `json:"pr"`
	Cap      int       `json:"cap"`
	Deadline time.Time `json:"deadline"`
}

type client struct {
	in  *bufio.Reader
	out io.Writer
	id  int
}

func runProtocol(role string, in io.Reader, out io.Writer) error {
	c := client{in: bufio.NewReaderSize(in, mcp.MaxResponseBytes), out: out}
	if err := c.initialize(); err != nil {
		return err
	}
	tools, err := c.listTools()
	if err != nil {
		return err
	}
	var found discovery
	if err := c.callTool("actions.discover", map[string]string{}, &found); err != nil {
		return err
	}
	if !found.matches(role, tools) {
		return errResponse
	}
	var preview planView
	if err := c.callTool("plans.preview", map[string]string{}, &preview); err != nil {
		return err
	}
	if preview.Role != role || preview.Repo == "" || preview.PR <= 0 || preview.Cap <= 0 || preview.Deadline.IsZero() {
		return errResponse
	}
	if role == plan.Coordinator {
		for _, child := range found.Children {
			var delegated struct {
				Role string `json:"role"`
			}
			if err := c.callTool("grants.delegate", map[string]string{"role": child}, &delegated); err != nil {
				return err
			}
			if delegated.Role != child {
				return errResponse
			}
		}
		return nil
	}

	var data map[string]json.RawMessage
	if err := c.callTool("actions.call", map[string]string{"action": found.Action, "key": "runtime-" + found.Action}, &data); err != nil {
		return err
	}
	if (role == plan.PRReader && len(data["pr"]) == 0) ||
		(role == plan.CheckReader && len(data["checks"]) == 0) {
		return errResponse
	}
	return nil
}

func (d discovery) matches(role string, tools map[string]bool) bool {
	if d.Role != role || !tools["actions.discover"] || !tools["plans.preview"] {
		return false
	}
	switch role {
	case plan.Coordinator:
		if d.Action != "" || tools["grants.delegate"] != (len(d.Children) > 0) || tools["actions.call"] {
			return false
		}
		seen := make(map[string]bool, len(d.Children))
		for _, child := range d.Children {
			if (child != plan.PRReader && child != plan.CheckReader) || seen[child] {
				return false
			}
			seen[child] = true
		}
		return true
	case plan.PRReader:
		return d.Action == plan.PRRead && len(d.Children) == 0 && tools["actions.call"] && !tools["grants.delegate"]
	case plan.CheckReader:
		return d.Action == plan.ChecksList && len(d.Children) == 0 && tools["actions.call"] && !tools["grants.delegate"]
	default:
		return false
	}
}

func (c *client) initialize() error {
	params := struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    struct{}       `json:"capabilities"`
		ClientInfo      implementation `json:"clientInfo"`
	}{
		ProtocolVersion: mcp.ProtocolVersion,
		ClientInfo:      implementation{Name: "agent-security-worker", Version: "1"},
	}
	var result struct {
		ProtocolVersion string         `json:"protocolVersion"`
		ServerInfo      implementation `json:"serverInfo"`
		Capabilities    struct {
			Tools map[string]json.RawMessage `json:"tools"`
		} `json:"capabilities"`
	}
	if err := c.request("initialize", params, &result); err != nil {
		return err
	}
	if result.ProtocolVersion != mcp.ProtocolVersion || result.ServerInfo.Name == "" || result.ServerInfo.Version == "" || result.Capabilities.Tools == nil {
		return errResponse
	}
	return c.send(rpcRequest{Version: jsonRPCVersion, Method: "notifications/initialized"})
}

func (c *client) listTools() (map[string]bool, error) {
	var result struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Type string `json:"type"`
			} `json:"inputSchema"`
		} `json:"tools"`
		NextCursor string `json:"nextCursor"`
	}
	if err := c.request("tools/list", nil, &result); err != nil {
		return nil, err
	}
	if result.NextCursor != "" {
		return nil, errResponse
	}
	tools := make(map[string]bool, len(result.Tools))
	for _, tool := range result.Tools {
		switch tool.Name {
		case "actions.discover", "plans.preview", "grants.delegate", "actions.call":
			if tool.InputSchema.Type != "object" || tools[tool.Name] {
				return nil, errResponse
			}
			tools[tool.Name] = true
		default:
			return nil, errResponse
		}
	}
	if !tools["actions.discover"] || !tools["plans.preview"] {
		return nil, errResponse
	}
	return tools, nil
}

func (c *client) callTool(name string, arguments map[string]string, data any) error {
	var result struct {
		IsError           bool `json:"isError"`
		StructuredContent struct {
			Decision string          `json:"decision"`
			Data     json.RawMessage `json:"data"`
		} `json:"structuredContent"`
	}
	if err := c.request("tools/call", toolParams{Name: name, Arguments: arguments}, &result); err != nil {
		return err
	}
	switch result.StructuredContent.Decision {
	case "denied", "needs_approval", "in_progress", "unknown":
		return errDecision
	case "ok":
		if !result.IsError && decodeObject(result.StructuredContent.Data, data) == nil {
			return nil
		}
	}
	return errResponse
}

func (c *client) request(method string, params, result any) error {
	c.id++
	if err := c.send(rpcRequest{Version: jsonRPCVersion, ID: c.id, Method: method, Params: params}); err != nil {
		return err
	}
	frame, err := readFrame(c.in, mcp.MaxResponseBytes)
	if err != nil {
		return errResponse
	}
	var response rpcResponse
	if decodeObject(frame, &response) != nil || response.Version != jsonRPCVersion ||
		response.ID != c.id || len(response.Error) != 0 || decodeObject(response.Result, result) != nil {
		return errResponse
	}
	return nil
}

func (c *client) send(request rpcRequest) error {
	frame, err := json.Marshal(request)
	if err != nil || len(frame) >= mcp.MaxRequestBytes {
		return errRequest
	}
	if err := writeFrame(c.out, append(frame, '\n')); err != nil {
		return errRequest
	}
	return nil
}

func decodeObject(data []byte, dest any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(data, dest) != nil {
		return errResponse
	}
	return nil
}

func readFrame(in *bufio.Reader, limit int) ([]byte, error) {
	frame, err := in.ReadSlice('\n')
	if err == io.EOF && len(frame) == 0 {
		return nil, io.EOF
	}
	if err != nil || len(frame) > limit {
		return nil, errors.New("invalid MCP frame")
	}
	return frame, nil
}

func writeFrame(out io.Writer, frame []byte) error {
	n, err := out.Write(frame)
	if err == nil && n != len(frame) {
		return io.ErrShortWrite
	}
	return err
}
