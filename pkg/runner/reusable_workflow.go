package runner

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/common/git"
	"github.com/nektos/act/pkg/model"
)

func newLocalReusableWorkflowExecutor(rc *RunContext) common.Executor {
	uses := rc.Run.Job().Uses
	if workflow, self := strings.CutPrefix(uses, "$/"); self {
		return func(ctx context.Context) error {
			source, err := rc.selfRepository(ctx)
			if err != nil {
				return err
			}
			return runRepositoryWorkflow(ctx, rc, source, workflow)
		}
	}
	return newReusableWorkflowExecutor(rc, rc.Config.Workdir, uses)
}

func newRemoteReusableWorkflowExecutor(rc *RunContext) common.Executor {
	uses := rc.Run.Job().Uses

	remoteReusableWorkflow := newRemoteReusableWorkflow(uses)
	if remoteReusableWorkflow == nil {
		return common.NewErrorExecutor(fmt.Errorf("expected format {owner}/{repo}/.github/workflows/{filename}@{ref}. Actual '%s' Input string was not in a correct format", uses))
	}

	// uses with safe filename makes the target directory look something like this {owner}-{repo}-.github-workflows-{filename}@{ref}
	// instead we will just use {owner}-{repo}@{ref} as our target directory. This should also improve performance when we are using
	// multiple reusable workflows from the same repository and ref since for each workflow we won't have to clone it again
	filename := fmt.Sprintf("%s/%s@%s", remoteReusableWorkflow.Org, remoteReusableWorkflow.Repo, remoteReusableWorkflow.Ref)
	workflowDir := fmt.Sprintf("%s/%s", rc.ActionCacheDir(), safeFilename(filename))

	if rc.Config.ActionCache != nil {
		return newActionCacheReusableWorkflowExecutor(rc, filename, remoteReusableWorkflow)
	}

	return func(ctx context.Context) error {
		err := newMutexExecutor(cloneIfRequired(rc, *remoteReusableWorkflow, workflowDir))(ctx)
		if err != nil {
			return err
		}
		_, sha, err := git.FindGitRevision(ctx, workflowDir)
		if err != nil {
			return err
		}
		source := &repositorySource{
			directory:  workflowDir,
			repository: remoteReusableWorkflow.Org + "/" + remoteReusableWorkflow.Repo,
			sha:        sha,
		}
		return runRepositoryWorkflow(ctx, rc, source, ".github/workflows/"+remoteReusableWorkflow.Filename)
	}
}

func newActionCacheReusableWorkflowExecutor(rc *RunContext, filename string, remoteReusableWorkflow *remoteReusableWorkflow) common.Executor {
	return func(ctx context.Context) error {
		ghctx := rc.getGithubContext(ctx)
		remoteReusableWorkflow.URL = ghctx.ServerURL
		sha, err := rc.Config.ActionCache.Fetch(ctx, filename, remoteReusableWorkflow.CloneURL(), remoteReusableWorkflow.Ref, ghctx.Token)
		if err != nil {
			return err
		}
		source := &repositorySource{
			repository: remoteReusableWorkflow.Org + "/" + remoteReusableWorkflow.Repo,
			cacheKey:   filename,
			sha:        sha,
		}
		return runRepositoryWorkflow(ctx, rc, source, ".github/workflows/"+remoteReusableWorkflow.Filename)
	}
}

func runRepositoryWorkflow(ctx context.Context, rc *RunContext, source *repositorySource, workflow string) error {
	if !isLocalActionPath(workflow) {
		return fmt.Errorf("workflow path %q resolves outside its repository", workflow)
	}
	planner, err := repositoryWorkflowPlanner(ctx, rc.Config.ActionCache, source, workflow)
	if err != nil {
		return err
	}
	return runReusableWorkflow(ctx, rc, source, planner)
}

func repositoryWorkflowPlanner(ctx context.Context, cache ActionCache, source *repositorySource, workflow string) (model.WorkflowPlanner, error) {
	file, err := source.archive(ctx, cache, workflow)
	if err != nil {
		return nil, fmt.Errorf("read reusable workflow %q at %s: %w", workflow, source.sha, err)
	}
	defer file.Close()
	archive := tar.NewReader(file)
	if _, err := archive.Next(); err != nil {
		return nil, fmt.Errorf("read reusable workflow %q at %s: %w", workflow, source.sha, err)
	}
	return model.NewSingleWorkflowPlanner(path.Base(workflow), archive)
}

var (
	executorLock sync.Mutex
)

func newMutexExecutor(executor common.Executor) common.Executor {
	return func(ctx context.Context) error {
		executorLock.Lock()
		defer executorLock.Unlock()

		return executor(ctx)
	}
}

func cloneIfRequired(rc *RunContext, remoteReusableWorkflow remoteReusableWorkflow, targetDirectory string) common.Executor {
	return common.NewConditionalExecutor(
		func(_ context.Context) bool {
			_, err := os.Stat(targetDirectory)
			notExists := errors.Is(err, fs.ErrNotExist)
			return notExists
		},
		func(ctx context.Context) error {
			remoteReusableWorkflow.URL = rc.getGithubContext(ctx).ServerURL
			return git.NewGitCloneExecutor(git.NewGitCloneExecutorInput{
				URL:         remoteReusableWorkflow.CloneURL(),
				Ref:         remoteReusableWorkflow.Ref,
				Dir:         targetDirectory,
				Token:       rc.Config.Token,
				OfflineMode: rc.Config.ActionOfflineMode,
			})(ctx)
		},
		nil,
	)
}

func newReusableWorkflowExecutor(rc *RunContext, directory string, workflow string) common.Executor {
	return func(ctx context.Context) error {
		workflowPath, err := joinUnder(directory, strings.TrimPrefix(workflow, "./"))
		if err != nil {
			return err
		}
		planner, err := model.NewWorkflowPlanner(workflowPath, true, false)
		if err != nil {
			return err
		}

		return runReusableWorkflow(ctx, rc, nil, planner)
	}
}

func runReusableWorkflow(ctx context.Context, rc *RunContext, source *repositorySource, planner model.WorkflowPlanner) error {
	plan, err := planner.PlanEvent("workflow_call")
	if err != nil {
		return err
	}
	runner, err := newReusableWorkflowRunner(rc, source)
	if err != nil {
		return err
	}
	return runner.NewPlanExecutor(plan)(ctx)
}

func NewReusableWorkflowRunner(rc *RunContext) (Runner, error) {
	return newReusableWorkflowRunner(rc, nil)
}

func newReusableWorkflowRunner(rc *RunContext, source *repositorySource) (Runner, error) {
	runner := &runnerImpl{
		config:    rc.Config,
		eventJSON: rc.EventJSON,
		source:    source,
		caller: &caller{
			runContext: rc,
		},
	}

	return runner.configure()
}

type remoteReusableWorkflow struct {
	URL      string
	Org      string
	Repo     string
	Filename string
	Ref      string
}

func (r *remoteReusableWorkflow) CloneURL() string {
	return fmt.Sprintf("%s/%s/%s", r.URL, r.Org, r.Repo)
}

func newRemoteReusableWorkflow(uses string) *remoteReusableWorkflow {
	// GitHub docs:
	// https://docs.github.com/en/actions/using-workflows/workflow-syntax-for-github-actions#jobsjob_iduses
	r := regexp.MustCompile(`^([^/]+)/([^/]+)/.github/workflows/([^@]+)@(.*)$`)
	matches := r.FindStringSubmatch(uses)
	if len(matches) != 5 {
		return nil
	}
	return &remoteReusableWorkflow{
		Org:      matches[1],
		Repo:     matches[2],
		Filename: matches[3],
		Ref:      matches[4],
		URL:      "https://github.com",
	}
}
