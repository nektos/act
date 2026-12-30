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
	// the first Ctrl+C cancels only the job context, a cancelled job gets no shell
	if cancelled := common.JobCancelContext(ctx); ctx.Err() != nil || (cancelled != nil && cancelled.Err() != nil) {
		return
	}
	shell, ok := rc.JobContainer.(container.Shell)
	if !ok {
		logger.Warnf("--shell needs a job container, none to open for job %s", rc.JobName)
		return
	}
	env := maps.Clone(rc.GetEnv())
	job := rc.Run.Job()
	if c := job.Container(); c != nil {
		maps.Copy(env, c.Env)
	}
	env = rc.withGithubEnv(ctx, rc.getGithubContext(ctx), env)
	rc.ApplyExtraPath(ctx, &env)
	// against the job environment, as for a run step, not the map the loop writes
	eval := rc.NewExpressionEvaluator(ctx)
	for k, v := range env {
		env[k] = eval.Interpolate(ctx, v)
	}

	// same precedence as a run step
	workdir := eval.Interpolate(ctx, job.Defaults.Run.WorkingDirectory)
	if workdir == "" {
		workdir = rc.Run.Workflow.Defaults.Run.WorkingDirectory
	}

	// an interrupt from outside cancels only the job context
	ctx, cancel := common.EarlyCancelContext(ctx)
	defer cancel()

	logger.Infof("Opening a shell in the container for job %s, exit it to continue", rc.JobName)
	if err := shell.Shell(env, workdir)(ctx); err != nil {
		logger.Warnf("shell in the container for job %s: %v", rc.JobName, err)
	}
}
