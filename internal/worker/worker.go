// Package worker verifies container isolation and runs the scripted MCP client.
package worker

import (
	"errors"
	"io"
	"strings"

	"github.com/optimm/Purrmit/internal/plan"
)

func Run(role string, in io.Reader, out io.Writer) error {
	switch role {
	case plan.Coordinator, plan.PRReader, plan.CheckReader:
	default:
		return errors.New("invalid worker role")
	}
	if err := verifyIsolation(); err != nil {
		return err
	}
	return withRelay(in, out, func(conn io.ReadWriter) error {
		return runProtocol(role, conn, conn)
	})
}

func verifyEnvironment(env []string) error {
	const path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "PATH":
			if value == path {
				continue
			}
		case "HOME":
			if value == "/" {
				continue
			}
		case "HOSTNAME":
			if len(value) == 12 && !strings.ContainsFunc(value, func(r rune) bool {
				return !strings.ContainsRune("0123456789abcdef", r)
			}) {
				continue
			}
		}
		return errors.New("worker environment contains an unexpected entry")
	}
	return nil
}
