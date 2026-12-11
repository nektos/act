//go:build !(WITHOUT_DOCKER || !(linux || darwin || windows || netbsd))

package container

import (
	"context"
	"errors"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMountedVolume(t *testing.T) {
	inspected := func(mounts ...container.MountPoint) client.ContainerInspectResult {
		return client.ContainerInspectResult{Container: container.InspectResponse{Mounts: mounts}}
	}
	daemonErr := errors.New("daemon exploded")

	tests := []struct {
		name    string
		res     client.ContainerInspectResult
		err     error
		want    string
		wantOK  bool
		wantErr error
	}{
		{
			name: "volume at the target",
			res: inspected(
				container.MountPoint{Type: mount.TypeVolume, Name: "act-job-env", Destination: "/var/run/act"},
				container.MountPoint{Type: mount.TypeVolume, Name: "act-toolcache", Destination: "/opt/hostedtoolcache"},
			),
			want:   "act-toolcache",
			wantOK: true,
		},
		{
			name:   "bind mount at the target is not a volume",
			res:    inspected(container.MountPoint{Type: mount.TypeBind, Source: "/srv/tools", Destination: "/opt/hostedtoolcache"}),
			wantOK: true,
		},
		{
			name:   "no mount at the target",
			res:    inspected(container.MountPoint{Type: mount.TypeVolume, Name: "act-toolcache", Destination: "/custom"}),
			wantOK: true,
		},
		{
			name: "no container",
			err:  cerrdefs.ErrNotFound,
		},
		{
			name:    "other inspect errors are returned",
			err:     daemonErr,
			wantErr: daemonErr,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cli := &fakeContainerInspectAPI{t: t, res: tt.res, err: tt.err}

			got, ok, err := mountedVolume(context.Background(), cli, "act-job", "/opt/hostedtoolcache")

			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, 1, cli.calls)
		})
	}
}

type fakeContainerInspectAPI struct {
	client.APIClient
	t     *testing.T
	res   client.ContainerInspectResult
	err   error
	calls int
}

func (f *fakeContainerInspectAPI) ContainerInspect(_ context.Context, containerID string, _ client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	f.t.Helper()
	f.calls++
	assert.Equal(f.t, "act-job", containerID)
	return f.res, f.err
}
