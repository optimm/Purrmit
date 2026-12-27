package launcher

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
)

func (d dockerCLI) attach(ctx context.Context, id string, handle func(io.Reader, io.Writer) error) error {
	stdin, send, err := os.Pipe()
	if err != nil {
		return errors.New("could not open Docker worker stdin")
	}
	defer stdin.Close()
	defer send.Close()
	receive, stdout, err := os.Pipe()
	if err != nil {
		return errors.New("could not open Docker worker stdout")
	}
	defer receive.Close()
	defer stdout.Close()

	attachCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := d.command(attachCtx, "container", "start", "--attach", "--interactive", id)
	cmd.Stdin, cmd.Stdout = stdin, stdout
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not attach Docker worker")
	}
	stdin.Close()
	stdout.Close()
	process := make(chan error, 1)
	worker := make(chan error, 1)
	go func() { process <- cmd.Wait() }()
	go func() { worker <- handle(receive, send) }()

	processDone, workerDone := process, worker
	defer func() {
		stop()
		send.Close()
		receive.Close()
		grace := time.NewTimer(attachExitGrace)
		defer grace.Stop()
		for processDone != nil || workerDone != nil {
			select {
			case <-processDone:
				processDone = nil
			case <-workerDone:
				workerDone = nil
			case <-grace.C:
				return
			}
		}
	}()

	var exitGrace <-chan time.Time
	for processDone != nil || workerDone != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-processDone:
			processDone = nil
			send.Close()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("Docker worker process failed")
			}
		case err := <-workerDone:
			workerDone = nil
			send.Close()
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("Docker worker stream failed")
			}
		case <-exitGrace:
			return errors.New("Docker worker did not complete its attached session")
		}
		if exitGrace == nil {
			timer := time.NewTimer(attachExitGrace)
			defer timer.Stop()
			exitGrace = timer.C
		}
	}
	return ctx.Err()
}
