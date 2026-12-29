package runner

import (
	"context"
	"maps"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/container"
)

// openShell opens an interactive shell in the job container, with the environment a step would
// see, and waits for it to exit. A shell that cannot be opened does not fail the job.
func (rc *RunContext) openShell(ctx context.Context) {
	logger := common.Logger(ctx)
	if ctx.Err() != nil {
		return
	}
	shell, ok := rc.JobContainer.(container.Shell)
	if !ok {
		logger.Warnf("--shell needs a job container, none to open for job %s", rc.JobName)
		return
	}
	env := maps.Clone(rc.GetEnv())
	env = rc.withGithubEnv(ctx, rc.getGithubContext(ctx), env)
	rc.ApplyExtraPath(ctx, &env)

	logger.Infof("Opening a shell in the container for job %s, exit it to continue", rc.JobName)
	if err := shell.Shell(env, "")(ctx); err != nil {
		logger.Warnf("shell in the container for job %s: %v", rc.JobName, err)
	}
}
