package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const rpcVersion = "2.0"

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var (
	parseError     = &rpcError{Code: -32700, Message: "Parse error"}
	invalidRequest = &rpcError{Code: -32600, Message: "Invalid request"}
	methodNotFound = &rpcError{Code: -32601, Message: "Method not found"}
	invalidParams  = &rpcError{Code: -32602, Message: "Invalid params"}
	internalError  = &rpcError{Code: -32603, Message: "Internal error"}
)

type request struct {
	id           json.RawMessage
	idKey        requestID
	method       string
	params       map[string]json.RawMessage
	notification bool
}

type requestID struct {
	isString bool
	text     string
	number   int64
}

type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func parseRequest(frame []byte) (request, *rpcError) {
	var req request
	if !utf8.Valid(frame) || !json.Valid(frame) {
		return req, parseError
	}
	fields, ok := object(frame)
	if !ok {
		return req, invalidRequest
	}
	var version string
	if json.Unmarshal(fields["jsonrpc"], &version) != nil || version != rpcVersion ||
		!readText(fields["method"], &req.method, 64) {
		return req, invalidRequest
	}
	if id, exists := fields["id"]; exists {
		req.idKey, ok = parseID(id)
		if !ok {
			return req, invalidRequest
		}
		req.id = id
	} else {
		req.notification = true
	}
	for key := range fields {
		switch key {
		case "jsonrpc", "id", "method", "params":
		default:
			return req, invalidRequest
		}
	}
	if params, exists := fields["params"]; exists {
		req.params, ok = object(params)
		if !ok {
			return req, invalidParams
		}
	}
	return req, nil
}

func parseID(raw json.RawMessage) (requestID, bool) {
	if raw[0] == '"' {
		var value string
		ok := json.Unmarshal(raw, &value) == nil && safeToken(value)
		return requestID{isString: true, text: value}, ok
	}
	value, err := strconv.ParseInt(string(raw), 10, 64)
	const maxExactInteger = 1<<53 - 1
	return requestID{number: value}, err == nil && value >= -maxExactInteger && value <= maxExactInteger
}

func validInitialize(params map[string]json.RawMessage, clientMetadata bool) bool {
	var protocol, name, version string
	if len(params) != 3 || !readText(params["protocolVersion"], &protocol, 32) {
		return false
	}
	capabilities, ok := object(params["capabilities"])
	if !ok || (!clientMetadata && len(capabilities) != 0) {
		return false
	}
	client, ok := object(params["clientInfo"])
	return ok && (clientMetadata || len(client) == 2) && readText(client["name"], &name, 128) && readText(client["version"], &version, 128)
}

func object(raw []byte) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, false
		}
		if _, exists := fields[name]; exists {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return nil, false
		}
		fields[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return fields, true
}

func readText(raw json.RawMessage, value *string, limit int) bool {
	if json.Unmarshal(raw, value) != nil || len(*value) > limit || strings.TrimSpace(*value) == "" {
		return false
	}
	for _, r := range *value {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

func fail(out io.Writer, req request, failure *rpcError) error {
	if !req.notification {
		writeResponse(out, response{ID: req.id, Error: failure})
	}
	return ErrProtocol
}

func writeResponse(out io.Writer, reply response) bool {
	reply.Version = rpcVersion
	encoded, err := json.Marshal(reply)
	if err != nil || len(encoded) >= MaxResponseBytes {
		return false
	}
	frame := append(encoded, '\n')
	n, err := out.Write(frame)
	return err == nil && n == len(frame)
}
