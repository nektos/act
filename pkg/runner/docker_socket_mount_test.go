package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDockerDaemonSocketMountPath(t *testing.T) {
	tests := []struct {
		name       string
		daemonPath string
		goos       string
		want       string
	}{
		{
			name:       "linux unix socket",
			daemonPath: "unix:///var/run/docker.sock",
			goos:       "linux",
			want:       "/var/run/docker.sock",
		},
		{
			name:       "linux raw path",
			daemonPath: "/run/user/1000/docker.sock",
			goos:       "linux",
			want:       "/run/user/1000/docker.sock",
		},
		{
			name:       "darwin docker desktop",
			daemonPath: "unix:///Users/me/.docker/run/docker.sock",
			goos:       "darwin",
			want:       "/Users/me/.docker/run/docker.sock",
		},
		{
			name:       "darwin colima uses vm socket",
			daemonPath: "unix:///Users/me/.colima/default/docker.sock",
			goos:       "darwin",
			want:       "/var/run/docker.sock",
		},
		{
			name:       "colima path stays unchanged on linux",
			daemonPath: "unix:///Users/me/.colima/default/docker.sock",
			goos:       "linux",
			want:       "/Users/me/.colima/default/docker.sock",
		},
		{
			name:       "windows npipe",
			daemonPath: "npipe:////./pipe/docker_engine",
			goos:       "windows",
			want:       "/var/run/docker.sock",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dockerDaemonSocketMountPath(tt.daemonPath, tt.goos))
		})
	}
}
