package runner

import (
	"context"
	"testing"
	"time"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/container"
	"github.com/nektos/act/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type shellContainer struct {
	*container.HostEnvironment
	env    map[string]string
	opened  int
	workdir string
	during  func(context.Context)
}

func (c *shellContainer) Shell(env map[string]string, workdir string) common.Executor {
	return func(ctx context.Context) error {
		if c.during != nil {
			c.during(ctx)
		}
		c.env = env
		c.workdir = workdir
		c.opened++
		return assert.AnError
	}
}

func TestOpenShell(t *testing.T) {
	workflow := &model.Workflow{Name: "ci", Jobs: map[string]*model.Job{"build": {}}}
	shell := &shellContainer{HostEnvironment: &container.HostEnvironment{}}
	job := workflow.Jobs["build"]
	job.Defaults.Run.WorkingDirectory = "subdir"
	require.NoError(t, job.RawContainer.Encode(map[string]any{"image": "alpine", "env": map[string]string{"BAR": "${{ env.FOO }}", "FOO": "${{ env.FOO }}"}}))
	rc := &RunContext{
		Config:       &Config{Workdir: "."},
		Run:          &model.Run{JobID: "build", Workflow: workflow},
		Env:          map[string]string{"FOO": "bar", shell.GetPathVariableName(): "/usr/bin"},
		ExtraPath:    []string{"/opt/tool/bin"},
		JobContainer: shell,
	}

	// a shell that fails is only logged, it must not change the job result
	rc.openShell(context.Background())

	assert.Equal(t, 1, shell.opened)
	// a value that names itself takes the job value
	assert.Equal(t, "bar", shell.env["FOO"])
	assert.Equal(t, "build", shell.env["GITHUB_JOB"])
	assert.Contains(t, shell.env[shell.GetPathVariableName()], "/opt/tool/bin")
	assert.NotContains(t, rc.Env, "GITHUB_JOB")
	assert.Equal(t, "bar", shell.env["BAR"])
	assert.Equal(t, "subdir", shell.workdir)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	rc.openShell(cancelled)
	assert.Equal(t, 1, shell.opened)

	// the first Ctrl+C cancels only the job context
	rc.openShell(common.WithJobCancelContext(context.Background(), cancelled))
	assert.Equal(t, 1, shell.opened)

	// an interrupt while the shell is open closes it
	jobCtx, interrupt := context.WithCancel(context.Background())
	shell.during = func(ctx context.Context) {
		interrupt()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Error("the shell context was not cancelled")
		}
	}
	rc.openShell(common.WithJobCancelContext(context.Background(), jobCtx))
	assert.Equal(t, 2, shell.opened)
}
