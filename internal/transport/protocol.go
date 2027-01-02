// Package transport carries human control requests over a local Unix socket.
package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/optimm/Purrmit/internal/control"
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

type wireOverview struct {
	control.Overview
	Profiles []json.RawMessage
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
	var profile json.RawMessage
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
		allowed["profile_name"] = &req.ProfileName
	case control.OpCreateProfile:
		allowed["profile"] = &profile
	case control.OpDeleteProfile:
		allowed["profile_name"] = &req.ProfileName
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
		optional := req.Op == control.OpPreview && (name == "checks" || name == "human_only" || name == "profile_name")
		if !optional && fields[name] == nil {
			return req, errInvalidMessage
		}
	}
	if fields["profile_name"] != nil && req.ProfileName == "" {
		return req, errInvalidMessage
	}
	if profile != nil {
		decoded, err := readProfile(profile)
		if err != nil {
			return req, err
		}
		req.Profile = &decoded
	}
	return req, nil
}

func readProfile(data []byte) (control.Profile, error) {
	var profile control.Profile
	fields, err := readObject(bytes.NewReader(data), maxRequestBytes)
	if err != nil {
		return profile, err
	}
	required := map[string]any{
		"Name": &profile.Name, "HumanOnly": &profile.HumanOnly, "Checks": &profile.Checks,
		"Minutes": &profile.Minutes, "Cap": &profile.Cap, "Credential": &profile.Credential,
	}
	if len(fields) != len(required) {
		return profile, errInvalidMessage
	}
	for name, destination := range required {
		if json.Unmarshal(fields[name], destination) != nil {
			return profile, errInvalidMessage
		}
	}
	return profile, nil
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
		var wire struct {
			control.Response
			Overview *wireOverview `json:"overview"`
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(&wire) != nil {
			return resp, errInvalidMessage
		}
		if overview := wire.Overview; overview != nil {
			if overview.Profiles != nil {
				overview.Overview.Profiles = make([]control.Profile, len(overview.Profiles))
				for i, data := range overview.Profiles {
					profile, err := readProfile(data)
					if err != nil {
						return resp, errInvalidMessage
					}
					overview.Overview.Profiles[i] = profile
				}
			}
			wire.Response.Overview = &overview.Overview
		}
		return wire.Response, nil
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
