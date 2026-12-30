package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os/exec"
	"time"
)

const (
	localModelHost         = "127.0.0.1"
	localModelPort         = "18473"
	localModelAddress      = localModelHost + ":" + localModelPort
	localModelURL          = "http://" + localModelAddress
	localModelStartTimeout = 45 * time.Second
)

var localModelHealthClient = &http.Client{
	Timeout: time.Second,
	Transport: &http.Transport{
		DialContext:            (&net.Dialer{Timeout: time.Second}).DialContext,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 8 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func localModelPortAvailable() bool {
	listener, err := net.Listen("tcp4", localModelAddress)
	if err != nil {
		return false
	}
	return listener.Close() == nil
}

func localModelCommand(ctx context.Context, server, model string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, server, "-m", model,
		"--host", localModelHost, "--port", localModelPort, "--offline", "--no-webui", "--no-mmproj",
		"-c", "2048", "-t", "2", "-tb", "2", "-np", "1", "-ngl", "auto", "--threads-http", "2",
		"--cache-ram", "0", "--reasoning", "off", "--jinja")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Dir = "/"
	return cmd
}

func launchLocalModel(ctx context.Context, server, model string) (<-chan struct{}, error) {
	cmd := localModelCommand(ctx, server, model)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return exited, nil
}

func waitForLocalModelReady(parent context.Context, exited <-chan struct{}) error {
	ctx, cancel := context.WithTimeout(parent, localModelStartTimeout)
	defer cancel()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if localModelHealthy(ctx, localModelHealthClient) {
			select {
			case <-exited:
				return errModelExited
			default:
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exited:
			return errModelExited
		case <-ticker.C:
		}
	}
}

func localModelHealthy(ctx context.Context, client *http.Client) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, localModelURL+"/health", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	const limit = 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return false
	}
	var health struct{ Status string }
	return json.Unmarshal(body, &health) == nil && health.Status == "ok"
}
