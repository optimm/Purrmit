//go:build (!darwin || ios) && (!linux || android)

package transport

import (
	"context"
	"errors"

	"github.com/optimm/Purrmit/internal/control"
)

var errUnsupported = errors.New("control sockets require OS peer authentication on Darwin or Linux")

func Serve(context.Context, string, func(string) (func(control.Request) (control.Response, error), error)) error {
	return errUnsupported
}

func ServeWithShutdown(context.Context, string, func(string) (func(control.Request) (control.Response, error), error), func()) error {
	return errUnsupported
}

func Call(context.Context, string, control.Request) (control.Response, error) {
	return control.Response{}, errUnsupported
}
