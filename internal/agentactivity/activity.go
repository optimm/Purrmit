// Package agentactivity stores approval and request metadata for local agent sessions.
package agentactivity

import (
	"errors"
	"net/http"
	"time"

	"github.com/optimm/Purrmit/internal/agentprofile"
	"github.com/optimm/Purrmit/internal/vault"
)

const (
	StatusActive    = "active"
	StatusRevoked   = "revoked"
	StatusExpired   = "expired"
	StatusExhausted = "exhausted"
	StatusDenied    = "denied"
	StatusClosed    = "closed"

	maxActive   = 32
	maxTerminal = 100
	maxCap      = 10
	maxDuration = 15 * time.Minute
)

const (
	reasonApproved            = "approval_granted"
	reasonStarted             = "attempt_reserved"
	reasonAllowed             = "upstream_allowed"
	reasonExpired             = "deadline_reached"
	reasonRevoked             = "operator_revoked"
	ReasonUpstreamUnavailable = "upstream_unavailable"
	ReasonExpired             = "expired"
	ReasonInterrupted         = "interrupted"
	ReasonLauncherUnverified  = "launcher_unverified"
	ReasonProfileUnavailable  = "profile_unavailable"
	ReasonProfileChanged      = "profile_changed"
	ReasonPolicyDenied        = "policy_denied"
	ReasonDisconnected        = "disconnected"
	ReasonVaultUnavailable    = "vault_unavailable"
	ReasonActivityUnavailable = "activity_unavailable"
)

var (
	ErrInvalid     = errors.New("invalid agent activity metadata")
	ErrUnavailable = errors.New("local agent activity is unavailable")
	ErrNotFound    = errors.New("agent activity session not found")
	ErrRevoked     = errors.New("agent activity session was revoked")
	ErrExpired     = errors.New("agent activity session expired")
	ErrExhausted   = errors.New("agent activity session request cap exhausted")
	ErrDenied      = errors.New("agent activity session was denied")
	ErrClosed      = errors.New("agent activity session closed")
	ErrBusy        = errors.New("agent activity session already has an attempt in progress")
	ErrCapacity    = errors.New("too many active agent activity sessions")
	ErrNoAttempt   = errors.New("agent activity session has no attempt in progress")
)

// Session records an approval and its lifecycle using public metadata.
type Session struct {
	ID         string
	Agent      string
	Profile    string
	Credential string
	Action     string
	Method     string
	Status     string
	StartedAt  time.Time
	ExpiresAt  time.Time
	Cap        int
	Attempts   int
	Events     []Event
}

// Event records one session decision or attempt using fixed reason codes.
type Event struct {
	At       time.Time
	Decision string
	Reason   string
	Attempt  int
}

// ValidID reports whether id is a 32-character lowercase hexadecimal session ID.
func ValidID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, char := range id {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func validScope(s Session) bool {
	if !vault.ValidName(s.Credential) || s.Cap < 1 || s.Cap > maxCap {
		return false
	}
	switch s.Agent {
	case agentprofile.AgentCodex, agentprofile.AgentClaude:
		if !vault.ValidName(s.Profile) {
			return false
		}
	case "unverified":
		if s.Profile != "" || s.Action != agentprofile.ActionModelsList {
			return false
		}
	default:
		return false
	}
	switch s.Action {
	case agentprofile.ActionModelsList:
		return s.Method == http.MethodGet
	case agentprofile.ActionAPIRead:
		return s.Method == http.MethodGet || s.Method == http.MethodHead
	default:
		return false
	}
}

func validDeniedReason(reason string) bool {
	switch reason {
	case ReasonUpstreamUnavailable, ReasonExpired, ReasonInterrupted, ReasonLauncherUnverified,
		ReasonProfileUnavailable, ReasonProfileChanged, ReasonPolicyDenied:
		return true
	default:
		return false
	}
}

func validEndReason(reason string) bool {
	switch reason {
	case ReasonDisconnected, ReasonExpired, ReasonInterrupted, ReasonVaultUnavailable, ReasonLauncherUnverified,
		ReasonProfileUnavailable, ReasonProfileChanged, ReasonPolicyDenied, ReasonActivityUnavailable:
		return true
	default:
		return false
	}
}

func validSession(s Session) bool {
	if !ValidID(s.ID) || !validScope(s) || s.StartedAt.IsZero() ||
		!s.ExpiresAt.After(s.StartedAt) || s.ExpiresAt.Sub(s.StartedAt) > maxDuration ||
		len(s.Events) == 0 || len(s.Events) > 2*s.Cap+2 {
		return false
	}
	first := s.Events[0]
	if first.Decision != "approved" || first.Reason != reasonApproved || first.Attempt != 0 || !first.At.Equal(s.StartedAt) {
		return false
	}

	status, attempts, pending := StatusActive, 0, false
	previous := first.At
	for _, event := range s.Events[1:] {
		if status != StatusActive || !validEventTime(event, previous, s.ExpiresAt) {
			return false
		}
		previous = event.At
		switch event.Decision {
		case "started":
			if pending || attempts == s.Cap || event.Reason != reasonStarted {
				return false
			}
			attempts++
			pending = true
		case "allowed":
			if !pending || event.Reason != reasonAllowed {
				return false
			}
			pending = false
			if attempts == s.Cap {
				status = StatusExhausted
			}
		case "denied":
			if !pending || !validDeniedReason(event.Reason) {
				return false
			}
			status = StatusDenied
		case "revoked":
			if event.Reason != reasonRevoked {
				return false
			}
			status = StatusRevoked
		case "expired":
			if event.Reason != reasonExpired {
				return false
			}
			status = StatusExpired
		case "closed":
			if !validEndReason(event.Reason) {
				return false
			}
			status = StatusClosed
		default:
			return false
		}
		if event.Attempt != attempts {
			return false
		}
	}
	return s.Status == status && s.Attempts == attempts
}

func validEventTime(event Event, previous, expiresAt time.Time) bool {
	if event.At.Before(previous) {
		return false
	}
	if event.Decision == "expired" {
		return event.At.Equal(expiresAt)
	}
	return event.At.Before(expiresAt)
}

func (s Session) statusError() error {
	switch s.Status {
	case StatusActive:
		return nil
	case StatusRevoked:
		return ErrRevoked
	case StatusExpired:
		return ErrExpired
	case StatusExhausted:
		return ErrExhausted
	case StatusDenied:
		return ErrDenied
	case StatusClosed:
		return ErrClosed
	default:
		return ErrUnavailable
	}
}

func (s *Session) record(at time.Time, decision, reason string) {
	s.Events = append(s.Events, Event{At: at, Decision: decision, Reason: reason, Attempt: s.Attempts})
}

func (s Session) pending() bool {
	return s.Events[len(s.Events)-1].Decision == "started"
}
