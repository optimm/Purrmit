//go:build !linux || android

package worker

import (
	"errors"
	"io"
)

func withRelay(_ io.Reader, _ io.Writer, _ func(io.ReadWriter) error) error {
	return errors.New("worker MCP relay requires Linux")
}
