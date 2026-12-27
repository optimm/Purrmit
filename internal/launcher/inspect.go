package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

type workerConfig struct {
	Entrypoint   []string
	Env          []string
	Volumes      map[string]json.RawMessage
	ExposedPorts map[string]json.RawMessage
	Healthcheck  *struct{ Test []string }
}

func (c workerConfig) isolated() bool {
	return slices.Equal(c.Entrypoint, []string{workerPath}) &&
		(len(c.Env) == 0 || slices.Equal(c.Env, []string{workerPathEnv})) &&
		len(c.Volumes) == 0 && len(c.ExposedPorts) == 0 &&
		(c.Healthcheck == nil || slices.Equal(c.Healthcheck.Test, []string{"NONE"}))
}

func (d dockerCLI) verifyImage(ctx context.Context, image string) error {
	var info struct {
		ID     string
		OS     string
		Config workerConfig
	}
	if err := d.inspect(ctx, "image", image, &info); err != nil {
		return err
	}
	if info.ID != image || info.OS != "linux" || !info.Config.isolated() {
		return errors.New("Docker worker image does not match the isolated worker configuration")
	}
	return nil
}

type workerHostConfig struct {
	NetworkMode       string
	IpcMode           string
	PidMode           string
	UTSMode           string
	CgroupnsMode      string
	ReadonlyRootfs    bool
	Privileged        bool
	AutoRemove        bool
	Init              *bool
	Binds             []string
	Mounts            []json.RawMessage
	Tmpfs             map[string]string
	VolumesFrom       []string
	Devices           []json.RawMessage
	DeviceRequests    []json.RawMessage
	DeviceCgroupRules []string
	GroupAdd          []string
	Links             []string
	PortBindings      map[string]json.RawMessage
	PublishAllPorts   bool
	CapAdd            []string
	CapDrop           []string
	SecurityOpt       []string
	NanoCpus          int64
	Memory            int64
	MemorySwap        int64
	PidsLimit         int64
	LogConfig         struct{ Type string }
	RestartPolicy     struct{ Name string }
}

func (c workerHostConfig) isolated() bool {
	privatePID := c.PidMode == "" || c.PidMode == "private"
	privateUTS := c.UTSMode == "" || c.UTSMode == "private"
	securityOpt := slices.Equal(c.SecurityOpt, []string{"no-new-privileges"}) ||
		slices.Equal(c.SecurityOpt, []string{"no-new-privileges=true"})
	return c.NetworkMode == "none" && c.IpcMode == "none" && privatePID && privateUTS && c.CgroupnsMode == "private" &&
		c.ReadonlyRootfs && !c.Privileged && c.AutoRemove && c.Init != nil && !*c.Init &&
		len(c.Binds) == 0 && len(c.Mounts) == 0 && len(c.Tmpfs) == 0 && len(c.VolumesFrom) == 0 &&
		len(c.Devices) == 0 && len(c.DeviceRequests) == 0 && len(c.DeviceCgroupRules) == 0 && len(c.GroupAdd) == 0 &&
		len(c.Links) == 0 && len(c.PortBindings) == 0 && !c.PublishAllPorts &&
		len(c.CapAdd) == 0 && slices.Equal(c.CapDrop, []string{"ALL"}) && securityOpt &&
		c.NanoCpus == workerCPUs && c.Memory == workerMemory && c.MemorySwap == workerMemory && c.PidsLimit == workerPIDs &&
		c.LogConfig.Type == "none" && (c.RestartPolicy.Name == "" || c.RestartPolicy.Name == "no")
}

func (d dockerCLI) verifyContainer(ctx context.Context, image, id, launch, role string) error {
	var info struct {
		ID              string
		Image           string
		Path            string
		Args            []string
		Mounts          []json.RawMessage
		State           struct{ Status string }
		HostConfig      workerHostConfig
		NetworkSettings struct {
			Networks map[string]json.RawMessage
		}
		Config struct {
			workerConfig
			User       string
			WorkingDir string
			Cmd        []string
			Tty        bool
			OpenStdin  bool
			StdinOnce  bool
			Labels     map[string]string
		}
	}
	if err := d.inspect(ctx, "container", id, &info); err != nil {
		return err
	}
	args := []string{"worker", role}
	if info.ID != id || info.Image != image || info.State.Status != "created" ||
		info.Path != workerPath || !slices.Equal(info.Args, args) || len(info.Mounts) != 0 ||
		!info.HostConfig.isolated() || !info.Config.isolated() ||
		info.Config.User != workerUser || info.Config.WorkingDir != "/" || !slices.Equal(info.Config.Cmd, args) ||
		info.Config.Tty || !info.Config.OpenStdin || !info.Config.StdinOnce || info.Config.Labels[launchLabel] != launch {
		return errors.New("Docker container does not match the isolated worker configuration")
	}
	for network := range info.NetworkSettings.Networks {
		if network != "none" {
			return errors.New("Docker container has an unexpected network")
		}
	}
	return nil
}
