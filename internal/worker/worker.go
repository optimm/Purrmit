// Package worker implements the offline, in-container isolation probe.
package worker

import (
	"errors"
	"io"
	"strings"

	"agent-security/internal/plan"
)

func Run(role string, in io.Reader, out io.Writer) error {
	var action string
	switch role {
	case plan.Coordinator:
		action = "DELEGATE\n"
	case plan.PRReader:
		action = "CALL " + plan.PRRead + "\n"
	case plan.CheckReader:
		action = "CALL " + plan.ChecksList + "\n"
	default:
		return errors.New("invalid worker role")
	}
	if err := verifyIsolation(); err != nil {
		return err
	}
	return runProtocol(action, in, out)
}

func runProtocol(action string, in io.Reader, out io.Writer) error {
	if _, err := io.WriteString(out, "READY\n"); err != nil {
		return err
	}
	if err := expect(in, "START\n"); err != nil {
		return err
	}
	if _, err := io.WriteString(out, action); err != nil {
		return err
	}
	return expect(in, "OK\n")
}

func expect(in io.Reader, token string) error {
	data := make([]byte, len(token))
	if _, err := io.ReadFull(in, data); err != nil || string(data) != token {
		return errors.New("invalid worker command from launcher")
	}
	return nil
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
