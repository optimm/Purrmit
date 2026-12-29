//go:build !darwin || !cgo

package agenthost

import (
	"context"
	"errors"
	"io"
)

func serveLocalAgent(context.Context, agentGrant, io.Writer) error {
	return errors.New("agent models requires native macOS approval and a cgo-enabled build")
}
