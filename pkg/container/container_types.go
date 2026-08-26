package container

import (
	"context"
	"io"

	"github.com/docker/go-connections/nat"
	"github.com/nektos/act/pkg/common"
)

// NewContainerInput the input for the New function
type NewContainerInput struct {
	Image       string
	Username    string
	Password    string
	Entrypoint  []string
	Cmd         []string
	WorkingDir  string
	Env         []string
	Binds       []string
	Mounts      map[string]string
	Name        string
	Stdout      io.Writer
	Stderr      io.Writer
	NetworkMode string
	Privileged  bool
	UsernsMode  string
	Platform    string
	Options     string
	// RestrictOptions rejects Options that reach host files, devices, or
	// namespaces, or that weaken container isolation. Set it when Options
	// come from a workflow rather than from the operator.
	RestrictOptions bool
	NetworkAliases  []string
	ExposedPorts    nat.PortSet
	PortBindings    nat.PortMap
	// CgroupnsMode and Tmpfs are operator-controlled settings applied outside
	// Options, so RestrictOptions does not check them.
	CgroupnsMode string
	Tmpfs        map[string]string
}

// UnsafeOptionsHint names the flag that lifts the restrictions on
// workflow-supplied container options.
const UnsafeOptionsHint = "pass --container-options-policy=allow to permit it"

// FileEntry is a file to copy to a container
type FileEntry struct {
	Name string
	Mode uint32
	Body string
}

// Container for managing docker run containers
type Container interface {
	Create(capAdd []string, capDrop []string) common.Executor
	Copy(destPath string, files ...*FileEntry) common.Executor
	CopyTarStream(ctx context.Context, destPath string, tarStream io.Reader) error
	CopyDir(destPath string, srcPath string, useGitIgnore bool) common.Executor
	GetContainerArchive(ctx context.Context, srcPath string) (io.ReadCloser, error)
	Pull(forcePull bool) common.Executor
	Start(attach bool) common.Executor
	Exec(command []string, env map[string]string, user, workdir string) common.Executor
	UpdateFromEnv(srcPath string, env *map[string]string) common.Executor
	UpdateFromImageEnv(env *map[string]string) common.Executor
	Remove() common.Executor
	Close() common.Executor
	ReplaceLogWriter(io.Writer, io.Writer) (io.Writer, io.Writer)
	GetHealth(ctx context.Context) Health
}

// NewDockerBuildExecutorInput the input for the NewDockerBuildExecutor function
type NewDockerBuildExecutorInput struct {
	ContextDir   string
	Dockerfile   string
	BuildContext io.Reader
	ImageTag     string
	Platform     string
}

// NewDockerPullExecutorInput the input for the NewDockerPullExecutor function
type NewDockerPullExecutorInput struct {
	Image     string
	ForcePull bool
	Platform  string
	Username  string
	Password  string
}

type Health int

const (
	HealthStarting Health = iota
	HealthHealthy
	HealthUnHealthy
)
