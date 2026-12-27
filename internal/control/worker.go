package control

import (
	"bufio"
	"io"
	"sync/atomic"

	"agent-security/internal/broker"
)

func (s *Service) launchRole(job *runtimeJob, role string, session broker.Session, command string, perform func() error) error {
	defer session.Close()
	if job.ctx.Err() != nil {
		return errRuntimeLauncher
	}
	if err := job.activeGrant(); err != nil {
		return err
	}
	var attached, duplicate atomic.Bool
	handled := make(chan error, 1)
	launchErr := s.runner.Run(job.ctx, role, func(input io.Reader, output io.Writer) error {
		if !attached.CompareAndSwap(false, true) {
			duplicate.Store(true)
			return errRuntimeProtocol
		}
		err := exchange(job, input, output, command, perform)
		session.Close()
		handled <- err
		return err
	})
	attached.Store(true)
	if duplicate.Load() {
		return errRuntimeProtocol
	}
	select {
	case err := <-handled:
		if err != nil {
			return err
		}
	default:
		return errRuntimeLauncher
	}
	if launchErr != nil || job.ctx.Err() != nil {
		return errRuntimeLauncher
	}
	s.mu.Lock()
	status := s.runs[job.version]
	status.Roles = append(status.Roles, role)
	s.mu.Unlock()
	return nil
}

func exchange(job *runtimeJob, input io.Reader, output io.Writer, command string, perform func() error) error {
	if input == nil || output == nil {
		return errRuntimeProtocol
	}
	reader := bufio.NewReaderSize(input, 64)
	if err := workerLine(job, reader, "READY\n"); err != nil {
		return err
	}
	if err := reply(output, "START\n"); err != nil {
		return err
	}
	if err := workerLine(job, reader, command); err != nil {
		return err
	}
	if err := perform(); err != nil {
		return err
	}
	if err := job.activeGrant(); err != nil {
		return err
	}
	if job.ctx.Err() != nil {
		return errRuntimeLauncher
	}
	if err := reply(output, "OK\n"); err != nil {
		return err
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return errRuntimeProtocol
	}
	return nil
}

func workerLine(job *runtimeJob, reader *bufio.Reader, expected string) error {
	if job.ctx.Err() != nil {
		return errRuntimeLauncher
	}
	line, err := reader.ReadSlice('\n')
	if err != nil || string(line) != expected || reader.Buffered() != 0 {
		return errRuntimeProtocol
	}
	if job.ctx.Err() != nil {
		return errRuntimeLauncher
	}
	return job.activeGrant()
}

func reply(output io.Writer, text string) error {
	if n, err := io.WriteString(output, text); err != nil || n != len(text) {
		return errRuntimeProtocol
	}
	return nil
}
