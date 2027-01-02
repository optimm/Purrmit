// Package launcher runs the trusted pilot worker image in a restricted local Docker container.
package launcher

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/optimm/Purrmit/internal/plan"
)

const (
	workerPath         = "/agent-security"
	workerUser         = "65532:65532"
	workerCPUs         = 500_000_000
	workerMemory       = 64 * 1024 * 1024
	workerPIDs         = 32
	workerPathEnv      = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	launchLabel        = "dev.agent-security.launch"
	commandTimeout     = 10 * time.Second
	cleanupTimeout     = 4 * time.Second
	attachExitGrace    = 2 * time.Second
	commandOutputLimit = 64 * 1024
)

var dockerID = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Docker names an image ID in the local Docker daemon at Socket.
type Docker struct {
	Image  string
	Socket string
}

// Validate checks the immutable image reference and the local socket path syntax.
func (d Docker) Validate() error {
	if !strings.HasPrefix(d.Image, "sha256:") || !dockerID.MatchString(strings.TrimPrefix(d.Image, "sha256:")) {
		return errors.New("worker image must be a full lowercase sha256 image ID")
	}
	if !filepath.IsAbs(d.Socket) || d.Socket == string(filepath.Separator) || filepath.Clean(d.Socket) != d.Socket ||
		strings.TrimSpace(d.Socket) != d.Socket || strings.ContainsAny(d.Socket, "%?#\\") || strings.ContainsFunc(d.Socket, unicode.IsControl) {
		return errors.New("Docker socket must be an absolute Unix socket path")
	}
	return nil
}

// Run starts one worker and gives handle its stdout and stdin. The streams are
// owned by Run and close on cancellation. The handler must return when the
// streams close or its context is canceled.
func (d Docker) Run(ctx context.Context, role string, handle func(io.Reader, io.Writer) error) (runErr error) {
	if err := d.Validate(); err != nil {
		return err
	}
	switch role {
	case plan.Coordinator, plan.PRReader, plan.CheckReader:
	default:
		return errors.New("unsupported worker role")
	}
	if handle == nil {
		return errors.New("worker stream handler is missing")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := os.Stat(d.Socket); err != nil || info.Mode()&os.ModeSocket == 0 {
		return errors.New("configured Docker Unix socket is unavailable")
	}
	binary, err := exec.LookPath("docker")
	if err != nil || !filepath.IsAbs(binary) {
		return errors.New("Docker CLI must be available on an absolute PATH entry")
	}
	configDir, err := os.MkdirTemp("", "agent-security-docker-")
	if err != nil {
		return errors.New("could not create private Docker CLI directory")
	}
	defer func() {
		if err := os.RemoveAll(configDir); err != nil {
			runErr = errors.Join(runErr, errors.New("could not remove private Docker CLI directory"))
		}
	}()
	cli := dockerCLI{binary: binary, socket: d.Socket, configDir: configDir}
	if err := cli.verifyImage(ctx, d.Image); err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return errors.New("could not create worker launch identifier")
	}
	launch := hex.EncodeToString(random[:])
	if err := ctx.Err(); err != nil {
		return err
	}

	// Let an in-flight create finish long enough to recover its container ID
	// even when the caller cancels. No canceled launch reaches start.
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commandTimeout)
	output, err := cli.output(createCtx, createArgs(d.Image, launch, role)...)
	uncertain := createCtx.Err() != nil
	cancel()
	id := strings.TrimSpace(string(output))
	if !dockerID.MatchString(id) {
		id = ""
	}
	defer func() {
		if err := cli.cleanup(id, launch, uncertain); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || id == "" {
		return errors.New("could not create Docker worker")
	}
	if err := cli.verifyContainer(ctx, d.Image, id, launch, role); err != nil {
		return err
	}
	return cli.attach(ctx, id, handle)
}

func createArgs(image, launch, role string) []string {
	return []string{
		"container", "create", "--pull", "never",
		"--name", "agent-security-" + launch, "--label", launchLabel + "=" + launch,
		"--rm", "--interactive", "--attach", "stdin", "--attach", "stdout", "--tty=false",
		"--network", "none", "--ipc", "none", "--cgroupns", "private", "--init=false",
		"--read-only", "--user", workerUser, "--workdir", "/",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--cpus", "0.5", "--memory", "64m", "--memory-swap", "64m", "--pids-limit", "32",
		"--log-driver", "none", "--no-healthcheck", "--entrypoint", workerPath,
		image, "worker", role,
	}
}

type dockerCLI struct {
	binary    string
	socket    string
	configDir string
}

func (d dockerCLI) command(ctx context.Context, args ...string) *exec.Cmd {
	argv := append([]string{"--config", d.configDir, "--host", "unix://" + d.socket}, args...)
	cmd := exec.CommandContext(ctx, d.binary, argv...)
	cmd.Dir = d.configDir
	cmd.Env = []string{
		"HOME=" + d.configDir,
		"DOCKER_CONFIG=" + d.configDir,
		"XDG_CONFIG_HOME=" + d.configDir,
		"TMPDIR=" + d.configDir,
		"PATH=/usr/bin:/bin",
	}
	cmd.WaitDelay = time.Second
	return cmd
}

type commandOutput struct{ buffer bytes.Buffer }

func (b *commandOutput) Write(p []byte) (int, error) {
	if len(p) > commandOutputLimit-b.buffer.Len() {
		return 0, errors.New("Docker CLI output limit exceeded")
	}
	return b.buffer.Write(p)
}

func (d dockerCLI) output(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	var output commandOutput
	cmd := d.command(ctx, args...)
	cmd.Stdout = &output
	err := cmd.Run()
	return output.buffer.Bytes(), err
}

func (d dockerCLI) inspect(ctx context.Context, object, id string, result any) error {
	output, err := d.output(ctx, object, "inspect", "--format", "{{json .}}", id)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || json.Unmarshal(output, result) != nil {
		return errors.New("could not inspect Docker " + object)
	}
	return nil
}

func (d dockerCLI) cleanup(id, launch string, uncertain bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if id != "" {
			if _, err := d.output(ctx, "container", "rm", "--force", "--volumes", id); err == nil {
				return nil
			}
		}
		// A create acknowledgment can be lost, and a worker can remove itself
		// before rm runs. Query the unique launch label to resolve either case.
		output, err := d.output(ctx, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "label="+launchLabel+"="+launch)
		if err == nil {
			found := strings.TrimSpace(string(output))
			switch {
			case found == "" && !uncertain:
				return nil
			case dockerID.MatchString(found) && (id == "" || found == id):
				id, uncertain = found, false
			case found != "":
				return errors.New("could not verify Docker worker for cleanup")
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("could not confirm Docker worker cleanup")
		case <-tick.C:
		}
	}
}
