package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/optimm/Purrmit/internal/plan"
)

const (
	testImage     = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testContainer = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testSecret    = "fake-private-data"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "docker" {
		os.Exit(fakeDocker())
	}
	os.Exit(m.Run())
}

func TestDockerValidation(t *testing.T) {
	valid := Docker{Image: testImage, Socket: "/var/run/local docker.sock"}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, image := range []string{"alpine:latest", "alpine@" + testImage, testImage[:30], strings.ToUpper(testImage), "--privileged"} {
		if err := (Docker{Image: image, Socket: valid.Socket}).Validate(); err == nil {
			t.Errorf("accepted invalid image %q", image)
		}
	}
	for _, socket := range []string{"docker.sock", "unix:///run/docker.sock", "tcp://127.0.0.1:2375", "/", "/var/../run/docker.sock", "/var/%2f.sock", "/var/docker.sock?x", "/var/docker.sock#x", "/var/docker.sock\n"} {
		if err := (Docker{Image: testImage, Socket: socket}).Validate(); err == nil {
			t.Errorf("accepted invalid socket %q", socket)
		}
	}
	docker, dir := testDocker(t, "normal")
	for _, role := range []string{"", "--privileged", "human", "pr-reader extra"} {
		if err := docker.Run(t.Context(), role, func(io.Reader, io.Writer) error { return nil }); err == nil {
			t.Errorf("accepted invalid role %q", role)
		}
	}
	if err := docker.Run(t.Context(), plan.Coordinator, nil); err == nil {
		t.Error("accepted missing callback")
	}
	if err := (Docker{Image: testImage, Socket: filepath.Join(dir, "mode")}).Run(t.Context(), plan.Coordinator, func(io.Reader, io.Writer) error { return nil }); err == nil {
		t.Error("accepted a regular file as a Unix socket")
	}
	if calls := readFakeInvocations(t, dir); len(calls) != 0 {
		t.Fatalf("invalid input reached fake Docker: %v", calls)
	}
}

func TestDockerRunsRestrictedWorker(t *testing.T) {
	docker, dir := testDocker(t, "normal")
	for _, name := range []string{"DOCKER_CONFIG", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "DOCKER_AUTH_CONFIG", "GITHUB_TOKEN", "XDG_CONFIG_HOME"} {
		t.Setenv(name, testSecret)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := docker.Run(ctx, plan.PRReader, exchange); err != nil {
		t.Fatal(err)
	}
	calls := readFakeInvocations(t, dir)
	if len(calls) != 5 {
		t.Fatalf("unexpected Docker calls: %v", calls)
	}
	configDir := calls[0].Args[1]
	for _, call := range calls {
		prefix := []string{"--config", configDir, "--host", "unix://" + docker.Socket}
		if !slices.Equal(call.Args[:4], prefix) || !call.InConfigDir || call.Perm != 0700 {
			t.Fatalf("CLI ran outside the configured private context: %+v", call)
		}
		expectedEnv := []string{
			"HOME=" + configDir, "DOCKER_CONFIG=" + configDir, "XDG_CONFIG_HOME=" + configDir,
			"TMPDIR=" + configDir, "PATH=/usr/bin:/bin",
		}
		slices.Sort(call.Env)
		slices.Sort(expectedEnv)
		if !slices.Equal(call.Env, expectedEnv) {
			t.Fatalf("CLI inherited unexpected environment: %q", call.Env)
		}
	}
	name := valueAfter(calls[1].Args, "--name")
	if !strings.HasPrefix(name, "agent-security-") || len(name) != len("agent-security-")+32 {
		t.Fatalf("missing unique container name: %q", name)
	}
	label := launchLabel + "=" + strings.TrimPrefix(name, "agent-security-")
	want := [][]string{
		{"image", "inspect", "--format", "{{json .}}", testImage},
		{"container", "create", "--pull", "never", "--name", name, "--label", label, "--rm", "--interactive",
			"--attach", "stdin", "--attach", "stdout", "--tty=false", "--network", "none", "--ipc", "none",
			"--cgroupns", "private", "--init=false", "--read-only", "--user", "65532:65532", "--workdir", "/",
			"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--cpus", "0.5", "--memory", "64m",
			"--memory-swap", "64m", "--pids-limit", "32", "--log-driver", "none", "--no-healthcheck", "--entrypoint",
			"/agent-security", testImage, "worker", plan.PRReader},
		{"container", "inspect", "--format", "{{json .}}", testContainer},
		{"container", "start", "--attach", "--interactive", testContainer},
		{"container", "rm", "--force", "--volumes", testContainer},
	}
	for i := range want {
		if !slices.Equal(calls[i].Args[4:], want[i]) {
			t.Errorf("Docker call %d = %q, want %q", i, calls[i].Args[4:], want[i])
		}
	}
	if _, err := os.Stat(configDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private Docker config was not removed: %v", err)
	}
	assertRemoved(t, dir)
}

func TestDockerRejectsUnsafeInspectionBeforeStart(t *testing.T) {
	beforeStart := []string{"image inspect", "container create", "container inspect", "container rm"}
	for _, tc := range []struct {
		mode string
		want []string
	}{
		{"image-env", []string{"image inspect"}},
		{"image-volume", []string{"image inspect"}},
		{"image-entrypoint", []string{"image inspect"}},
		{"image-overflow", []string{"image inspect"}},
		{"container-mount", beforeStart},
		{"docker-socket-bind", beforeStart},
		{"control-socket-mount", beforeStart},
		{"container-env", beforeStart},
		{"container-network", beforeStart},
		{"malformed-create", []string{"image inspect", "container create", "container ls", "container rm"}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			docker, dir := testDocker(t, tc.mode)
			err := docker.Run(t.Context(), plan.CheckReader, func(io.Reader, io.Writer) error {
				t.Error("unsafe worker started")
				return nil
			})
			if err == nil || strings.Contains(err.Error(), testSecret) {
				t.Fatalf("wanted sanitized launch failure, got %v", err)
			}
			assertOperations(t, dir, tc.want)
			assertRemoved(t, dir)
		})
	}
}

func TestDockerRemovesFailedOrExitedWorker(t *testing.T) {
	for _, mode := range []string{"worker-failure", "handler-failure", "auto-removed"} {
		t.Run(mode, func(t *testing.T) {
			docker, dir := testDocker(t, mode)
			handler := exchange
			if mode == "handler-failure" {
				handler = func(io.Reader, io.Writer) error { return errors.New(testSecret) }
			}
			err := docker.Run(t.Context(), plan.Coordinator, handler)
			if mode == "auto-removed" && err != nil {
				t.Fatal(err)
			}
			if mode != "auto-removed" && (err == nil || strings.Contains(err.Error(), testSecret)) {
				t.Fatalf("wanted sanitized worker failure, got %v", err)
			}
			assertRemoved(t, dir)
		})
	}
}

func TestDockerCancellationClosesAttachment(t *testing.T) {
	for _, mode := range []string{"blocked-read", "blocked-write"} {
		t.Run(mode, func(t *testing.T) {
			docker, dir := testDocker(t, mode)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			attached := make(chan struct{})
			handled := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- docker.Run(ctx, plan.Coordinator, func(from io.Reader, to io.Writer) error {
					defer close(handled)
					input := bufio.NewReader(from)
					if _, err := input.ReadString('\n'); err != nil {
						return err
					}
					close(attached)
					if mode == "blocked-write" {
						_, err := io.WriteString(to, strings.Repeat("x", 1<<20))
						return err
					}
					_, err := input.ReadString('\n')
					return err
				})
			}()
			select {
			case <-attached:
			case err := <-result:
				t.Fatalf("worker failed to attach: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not attach")
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("wanted context cancellation, got %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Docker launch did not cancel")
			}
			select {
			case <-handled:
			default:
				t.Fatal("worker callback did not return")
			}
			assertOperations(t, dir, []string{"image inspect", "container create", "container inspect", "container start", "container rm"})
			assertRemoved(t, dir)
		})
	}
}

func TestDockerCancellationDuringCreateRemovesStoppedWorker(t *testing.T) {
	docker, dir := testDocker(t, "delayed-create")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- docker.Run(ctx, plan.Coordinator, func(io.Reader, io.Writer) error {
			t.Error("canceled worker started")
			return nil
		})
	}()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-tick.C:
			if _, err := os.Stat(filepath.Join(dir, "worker")); err == nil {
				cancel()
				if err := os.WriteFile(filepath.Join(dir, "release-create"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("wanted context cancellation, got %v", err)
			}
			assertOperations(t, dir, []string{"image inspect", "container create", "container rm"})
			assertRemoved(t, dir)
			return
		case <-deadline:
			t.Fatal("worker creation did not complete")
		}
	}
}

func exchange(from io.Reader, to io.Writer) error {
	input := bufio.NewReader(from)
	line, err := input.ReadString('\n')
	if err != nil || line != "READY\n" {
		return errors.New("worker did not send readiness")
	}
	if _, err := io.WriteString(to, "START\n"); err != nil {
		return err
	}
	if _, err := input.ReadByte(); !errors.Is(err, io.EOF) {
		return errors.New("worker did not close cleanly")
	}
	return nil
}

func testDocker(t *testing.T, mode string) (Docker, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "agent-docker-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "docker")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	socket := filepath.Join(dir, "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	return Docker{Image: testImage, Socket: socket}, dir
}

func assertRemoved(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "worker")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fake container was left behind: %v", err)
	}
}

func assertOperations(t *testing.T, dir string, want []string) {
	t.Helper()
	var got []string
	for _, call := range readFakeInvocations(t, dir) {
		got = append(got, strings.Join(call.Args[4:6], " "))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Docker calls %q, want %q", got, want)
	}
}

type fakeInvocation struct {
	Args        []string
	Env         []string
	InConfigDir bool
	Perm        os.FileMode
}

func readFakeInvocations(t *testing.T, dir string) []fakeInvocation {
	t.Helper()
	file, err := os.Open(filepath.Join(dir, "invocations"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var calls []fakeInvocation
	decoder := json.NewDecoder(file)
	for decoder.More() {
		var call fakeInvocation
		if err := decoder.Decode(&call); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, call)
	}
	return calls
}

func fakeDocker() int {
	args := os.Args[1:]
	if len(args) < 6 {
		return 4
	}
	dir := filepath.Dir(os.Args[0])
	modeBytes, err := os.ReadFile(filepath.Join(dir, "mode"))
	if err != nil {
		return 4
	}
	mode := string(modeBytes)
	workingDir, err := os.Stat(".")
	if err != nil {
		return 4
	}
	configInfo, err := os.Stat(args[1])
	if err != nil {
		return 4
	}
	log, err := os.OpenFile(filepath.Join(dir, "invocations"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return 4
	}
	if err := json.NewEncoder(log).Encode(fakeInvocation{Args: args, Env: os.Environ(), InConfigDir: os.SameFile(workingDir, configInfo), Perm: configInfo.Mode().Perm()}); err != nil {
		return 4
	}
	log.Close()
	statePath := filepath.Join(dir, "worker")
	args = args[4:]
	switch strings.Join(args[:2], " ") {
	case "image inspect":
		fakeImageInspect(mode)
	case "container create":
		label := strings.TrimPrefix(valueAfter(args, "--label"), launchLabel+"=")
		role := args[len(args)-1]
		if err := os.WriteFile(statePath, []byte(label+"\n"+role), 0600); err != nil {
			return 4
		}
		if mode == "malformed-create" {
			fmt.Println(testSecret)
			return 4
		}
		if mode == "delayed-create" {
			for {
				if _, err := os.Stat(filepath.Join(dir, "release-create")); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		fmt.Println(testContainer)
	case "container inspect":
		state, err := os.ReadFile(statePath)
		if err != nil {
			return 4
		}
		label, role, _ := strings.Cut(string(state), "\n")
		fakeContainerInspect(mode, label, role)
	case "container start":
		fmt.Fprintln(os.Stderr, testSecret)
		fmt.Println("READY")
		if mode == "blocked-read" || mode == "blocked-write" {
			for {
				time.Sleep(time.Second)
			}
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || line != "START\n" || mode == "worker-failure" {
			return 4
		}
		if mode == "auto-removed" {
			os.Remove(statePath)
		}
	case "container ls":
		if _, err := os.Stat(statePath); err == nil {
			fmt.Println(testContainer)
		}
	case "container rm":
		if args[len(args)-1] != testContainer || os.Remove(statePath) != nil {
			return 4
		}
	default:
		return 4
	}
	return 0
}

func fakeImageInspect(mode string) {
	config := map[string]any{"Entrypoint": []string{workerPath}, "Env": []string{workerPathEnv}}
	switch mode {
	case "image-env":
		config["Env"] = []string{"GITHUB_TOKEN=" + testSecret}
	case "image-volume":
		config["Volumes"] = map[string]any{"/external": struct{}{}}
	case "image-entrypoint":
		config["Entrypoint"] = []string{"/wrong"}
	case "image-overflow":
		config["Env"] = []string{strings.Repeat("x", 2*commandOutputLimit)}
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"Id": testImage, "Os": "linux", "Config": config})
}

func fakeContainerInspect(mode, launch, role string) {
	info := map[string]any{
		"Id": testContainer, "Image": testImage, "Path": workerPath, "Args": []string{"worker", role},
		"State": map[string]any{"Status": "created"},
		"HostConfig": map[string]any{
			"NetworkMode": "none", "IpcMode": "none", "CgroupnsMode": "private", "ReadonlyRootfs": true,
			"AutoRemove": true, "Init": false, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
			"NanoCpus": workerCPUs, "Memory": workerMemory, "MemorySwap": workerMemory, "PidsLimit": workerPIDs,
			"LogConfig": map[string]string{"Type": "none"}, "RestartPolicy": map[string]string{"Name": "no"},
		},
		"Config": map[string]any{
			"Entrypoint": []string{workerPath}, "Env": []string{workerPathEnv}, "User": workerUser, "WorkingDir": "/",
			"Cmd": []string{"worker", role}, "OpenStdin": true, "StdinOnce": true, "Labels": map[string]string{launchLabel: launch},
			"Healthcheck": map[string]any{"Test": []string{"NONE"}},
		},
	}
	switch mode {
	case "container-mount":
		info["Mounts"] = []map[string]string{{"Type": "bind", "Source": "/host/" + testSecret + ".pem", "Destination": "/app-key.pem"}}
	case "docker-socket-bind":
		info["HostConfig"].(map[string]any)["Binds"] = []string{"/var/run/docker.sock:/var/run/docker.sock:ro"}
	case "control-socket-mount":
		info["HostConfig"].(map[string]any)["Mounts"] = []map[string]any{
			{"Type": "bind", "Source": "/host/ctl.sock", "Target": "/ctl.sock", "ReadOnly": true},
		}
	case "container-env":
		info["Config"].(map[string]any)["Env"] = []string{workerPathEnv, "GITHUB_TOKEN=" + testSecret}
	case "container-network":
		info["NetworkSettings"] = map[string]any{"Networks": map[string]any{"none": struct{}{}, "bridge": struct{}{}}}
	}
	json.NewEncoder(os.Stdout).Encode(info)
}

func valueAfter(args []string, key string) string {
	i := slices.Index(args, key)
	if i == -1 || i+1 >= len(args) {
		return ""
	}
	return args[i+1]
}
