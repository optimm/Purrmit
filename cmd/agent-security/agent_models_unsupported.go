//go:build !darwin || !cgo

package main

import (
	"context"
	"errors"
	"io"
)

func serveLocalModels(context.Context, modelGrant, io.Writer) error {
	return errors.New("agent models requires native macOS approval and a cgo-enabled build")
}
