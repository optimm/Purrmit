// Package transport carries human control requests over a local Unix socket.
package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"agent-security/internal/control"
)

const (
	maxRequestBytes  = 64 << 10
	maxResponseBytes = 1 << 20
)

var (
	errInvalidMessage = errors.New("invalid control message")
	errMessageTooLong = errors.New("control message is too large")
	errRequestFailed  = errors.New("control request failed")
)

type wireReply struct {
	Response *control.Response `json:"response,omitempty"`
	Error    string            `json:"error,omitempty"`
}

// Each direction carries one JSON object, with EOF marking the end of the frame.
func readObject(r io.Reader, limit int64) (map[string]json.RawMessage, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errMessageTooLong
	}
	if !utf8.Valid(data) {
		return nil, errInvalidMessage
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errInvalidMessage
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, errInvalidMessage
		}
		if _, exists := fields[name]; exists {
			return nil, errInvalidMessage
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return nil, errInvalidMessage
		}
		fields[name] = value
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errInvalidMessage
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errInvalidMessage
	}
	return fields, nil
}

func readRequest(r io.Reader) (control.Request, error) {
	var req control.Request
	fields, err := readObject(r, maxRequestBytes)
	if err != nil {
		return req, err
	}
	if err := json.Unmarshal(fields["op"], &req.Op); err != nil {
		return req, errInvalidMessage
	}
	allowed := map[string]any{"op": &req.Op}
	switch req.Op {
	case control.OpPreview:
		allowed["repo"] = &req.Repo
		allowed["pr"] = &req.PR
		allowed["duration"] = &req.Duration
		allowed["cap"] = &req.Cap
		allowed["checks"] = &req.Checks
		allowed["human_only"] = &req.HumanOnly
	case control.OpApprove, control.OpReject:
		allowed["version"] = &req.Version
		allowed["digest"] = &req.Digest
	case control.OpRun, control.OpRead, control.OpRevoke, control.OpReceipt:
		allowed["grant_id"] = &req.GrantID
	case control.OpOverview:
		// Overview takes no arguments.
	default:
		return req, errInvalidMessage
	}
	for name, value := range fields {
		destination, ok := allowed[name]
		if !ok || json.Unmarshal(value, destination) != nil {
			return req, errInvalidMessage
		}
	}
	for name := range allowed {
		if name != "checks" && name != "human_only" && fields[name] == nil {
			return req, errInvalidMessage
		}
	}
	return req, nil
}

func readResponse(r io.Reader) (control.Response, error) {
	var resp control.Response
	fields, err := readObject(r, maxResponseBytes)
	if err != nil {
		return resp, err
	}
	if len(fields) != 1 {
		return resp, errInvalidMessage
	}
	if failure, ok := fields["error"]; ok {
		var message string
		if json.Unmarshal(failure, &message) != nil {
			return resp, errInvalidMessage
		}
		if err := control.ErrorFromPublic(message); err != nil {
			return resp, err
		}
		return resp, errRequestFailed
	}
	if data, ok := fields["response"]; ok {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(&resp) == nil {
			return resp, nil
		}
	}
	return resp, errInvalidMessage
}

func encodeMessage(value any, limit int) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, errInvalidMessage
	}
	if len(data) > limit {
		return nil, errMessageTooLong
	}
	return data, nil
}
