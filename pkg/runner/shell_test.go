package runner

import (
	"context"
	"testing"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/container"
	"github.com/nektos/act/pkg/model"
	"github.com/stretchr/testify/assert"
)

type shellContainer struct {
	*container.HostEnvironment
	env    map[string]string
	opened int
}

func (c *shellContainer) Shell(env map[string]string, _ string) common.Executor {
	return func(_ context.Context) error {
		c.env = env
		c.opened++
		return assert.AnError
	}
}

func TestOpenShell(t *testing.T) {
	workflow := &model.Workflow{Name: "ci", Jobs: map[string]*model.Job{"build": {}}}
	shell := &shellContainer{HostEnvironment: &container.HostEnvironment{}}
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
	assert.Equal(t, "bar", shell.env["FOO"])
	assert.Equal(t, "build", shell.env["GITHUB_JOB"])
	assert.Contains(t, shell.env[shell.GetPathVariableName()], "/opt/tool/bin")
	assert.NotContains(t, rc.Env, "GITHUB_JOB")

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	rc.openShell(cancelled)
	assert.Equal(t, 1, shell.opened)
}
