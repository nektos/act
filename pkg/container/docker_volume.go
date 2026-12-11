//go:build !(WITHOUT_DOCKER || !(linux || darwin || windows || netbsd))

package container

import (
	"context"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"github.com/nektos/act/pkg/common"
)

// MountedVolume returns the name of the volume that an existing container
// mounts at target. It reports false when there is no such container, or when
// the container mounts no volume there.
func MountedVolume(ctx context.Context, containerName string, target string) (string, bool, error) {
	cli, err := GetDockerClient(ctx)
	if err != nil {
		return "", false, err
	}
	defer cli.Close()

	return mountedVolume(ctx, cli, containerName, target)
}

func mountedVolume(ctx context.Context, cli client.APIClient, containerName string, target string) (string, bool, error) {
	inspected, err := cli.ContainerInspect(ctx, containerName, client.ContainerInspectOptions{})
	if cerrdefs.IsNotFound(err) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	for _, m := range inspected.Container.Mounts {
		if m.Type == mount.TypeVolume && m.Destination == target {
			return m.Name, true, nil
		}
	}
	return "", false, nil
}

func NewDockerVolumeRemoveExecutor(volumeName string, force bool) common.Executor {
	return func(ctx context.Context) error {
		cli, err := GetDockerClient(ctx)
		if err != nil {
			return err
		}
		defer cli.Close()

		list, err := cli.VolumeList(ctx, client.VolumeListOptions{})
		if err != nil {
			return err
		}

		for _, vol := range list.Items {
			if vol.Name == volumeName {
				return removeExecutor(volumeName, force)(ctx)
			}
		}

		// Volume not found - do nothing
		return nil
	}
}

func removeExecutor(volume string, force bool) common.Executor {
	return func(ctx context.Context) error {
		logger := common.Logger(ctx)
		logger.Debugf("%sdocker volume rm %s", logPrefix, volume)

		if common.Dryrun(ctx) {
			return nil
		}

		cli, err := GetDockerClient(ctx)
		if err != nil {
			return err
		}
		defer cli.Close()

		_, err = cli.VolumeRemove(ctx, volume, client.VolumeRemoveOptions{Force: force})
		return err
	}
}
