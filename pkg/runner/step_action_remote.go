package runner

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	gogit "github.com/go-git/go-git/v5"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/common/git"
	"github.com/nektos/act/pkg/model"
)

type stepActionRemote struct {
	Step                *model.Step
	RunContext          *RunContext
	compositeRunContext *RunContext
	compositeSteps      *compositeSteps
	readAction          readAction
	runAction           runAction
	action              *model.Action
	env                 map[string]string
	remoteAction        *remoteAction
	cacheDir            string
	resolvedSha         string
	clonedSha           string
	clonedRevisionErr   error
	selfSource          *repositorySource
	selfInvocation      string
	selfMaterialized    bool
}

var (
	stepActionRemoteNewCloneExecutor = git.NewGitCloneExecutor
)

func (sar *stepActionRemote) prepareActionExecutor() common.Executor {
	return func(ctx context.Context) error {
		if sar.remoteAction != nil && sar.action != nil {
			// we are already good to run
			return nil
		}

		if actionPath, self := strings.CutPrefix(sar.Step.Uses, "$/"); self {
			return sar.prepareSelfAction(ctx, actionPath)
		}
		sar.remoteAction = newRemoteAction(sar.Step.Uses)
		if sar.remoteAction == nil {
			return fmt.Errorf("Expected format {org}/{repo}[/path]@ref. Actual '%s' Input string was not in a correct format", sar.Step.Uses)
		}

		github := sar.getGithubContext(ctx)
		sar.remoteAction.URL = github.ServerURL

		if sar.remoteAction.IsCheckout() && isLocalCheckout(github, sar.Step) && !sar.RunContext.Config.NoSkipCheckout {
			common.Logger(ctx).Debugf("Skipping local actions/checkout because workdir was already copied")
			return nil
		}

		for _, action := range sar.RunContext.Config.ReplaceGheActionWithGithubCom {
			if strings.EqualFold(fmt.Sprintf("%s/%s", sar.remoteAction.Org, sar.remoteAction.Repo), action) {
				sar.remoteAction.URL = "https://github.com"
				github.Token = sar.RunContext.Config.ReplaceGheActionTokenWithGithubCom
			}
		}
		if sar.RunContext.Config.ActionCache != nil {
			cache := sar.RunContext.Config.ActionCache

			var err error
			sar.cacheDir = fmt.Sprintf("%s/%s", sar.remoteAction.Org, sar.remoteAction.Repo)
			repoURL := sar.remoteAction.URL + "/" + sar.cacheDir
			repoRef := sar.remoteAction.Ref
			sar.resolvedSha, err = cache.Fetch(ctx, sar.cacheDir, repoURL, repoRef, github.Token)
			if err != nil {
				return fmt.Errorf("failed to fetch \"%s\" version \"%s\": %w", repoURL, repoRef, err)
			}

			return sar.readRemoteAction(ctx, sar.resolvedSha, sar.cachedActionReader(ctx))
		}

		actionDir := sar.actionDir()
		gitClone := stepActionRemoteNewCloneExecutor(git.NewGitCloneExecutorInput{
			URL:         sar.remoteAction.CloneURL(),
			Ref:         sar.remoteAction.Ref,
			Dir:         actionDir,
			Token:       github.Token,
			OfflineMode: sar.RunContext.Config.ActionOfflineMode,
		})
		var ntErr common.Executor
		if err := gitClone(ctx); err != nil {
			if errors.Is(err, git.ErrShortRef) {
				return fmt.Errorf("Unable to resolve action `%s`, the provided ref `%s` is the shortened version of a commit SHA, which is not supported. Please use the full commit SHA `%s` instead",
					sar.Step.Uses, sar.remoteAction.Ref, err.(*git.Error).Commit())
			} else if errors.Is(err, gogit.ErrForceNeeded) { // TODO: figure out if it will be easy to shadow/alias go-git err's
				ntErr = common.NewInfoExecutor("Non-terminating error while running 'git clone': %v", err)
			} else {
				return err
			}
		}

		remoteReader := func(_ context.Context) actionYamlReader {
			return rootedActionReader(actionDir, sar.remoteAction.Path)
		}

		return common.NewPipelineExecutor(
			ntErr,
			func(ctx context.Context) error {
				if err := sar.readRemoteAction(ctx, actionDir, remoteReader(ctx)); err != nil {
					return err
				}
				if sar.action != nil && sar.action.Runs.Using.IsComposite() {
					_, sar.clonedSha, sar.clonedRevisionErr = git.FindGitRevision(ctx, actionDir)
				}
				return nil
			},
		)(ctx)
	}
}

func (sar *stepActionRemote) prepareSelfAction(ctx context.Context, actionPath string) error {
	if strings.HasPrefix(actionPath, "/") || strings.ContainsAny(actionPath, "@\\") || !isLocalActionPath(actionPath) {
		return fmt.Errorf("invalid self-repository action path %q", sar.Step.Uses)
	}
	if actionPath = path.Clean(actionPath); actionPath == "." {
		actionPath = ""
	}
	source, err := sar.RunContext.selfRepository(ctx)
	if err != nil {
		return err
	}
	sar.selfSource = source
	sar.selfInvocation = getScriptName(sar.RunContext, sar.Step)
	org, repo, _ := strings.Cut(source.repository, "/")
	sar.remoteAction = &remoteAction{Org: org, Repo: repo, Path: actionPath, Ref: source.sha}
	return sar.readRemoteAction(ctx, sar.actionDir(), sar.cachedActionReader(ctx))
}

func (sar *stepActionRemote) cachedActionReader(ctx context.Context) actionYamlReader {
	return func(filename string) (io.Reader, io.Closer, error) {
		actionFile := path.Join(sar.remoteAction.Path, filename)
		for i := 0; i < maxSymlinkDepth; i++ {
			archive, err := sar.actionArchive(ctx, actionFile)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil, os.ErrNotExist
			}
			if err != nil {
				return nil, nil, fmt.Errorf("open action metadata %q for %s: %w", actionFile, sar.Step.Uses, err)
			}
			reader := tar.NewReader(archive)
			header, err := reader.Next()
			if err != nil {
				_ = archive.Close()
				if err == io.EOF || errors.Is(err, fs.ErrNotExist) {
					return nil, nil, os.ErrNotExist
				}
				return nil, nil, fmt.Errorf("read action metadata %q for %s: %w", actionFile, sar.Step.Uses, err)
			}
			if header.FileInfo().Mode()&os.ModeSymlink == 0 {
				return reader, archive, nil
			}
			_ = archive.Close()
			actionFile, err = symlinkJoin(actionFile, header.Linkname, ".")
			if err != nil {
				return nil, nil, err
			}
		}
		return nil, nil, fmt.Errorf("max depth %d of symlinks exceeded while reading %s", maxSymlinkDepth, actionFile)
	}
}

func (sar *stepActionRemote) hasArchive() bool {
	return sar.selfSource != nil || sar.cacheDir != ""
}

func (sar *stepActionRemote) actionArchive(ctx context.Context, prefix string) (io.ReadCloser, error) {
	cache := sar.RunContext.Config.ActionCache
	if sar.selfSource != nil {
		return sar.selfSource.archive(ctx, cache, prefix)
	}
	return cache.GetTarArchive(ctx, sar.cacheDir, sar.resolvedSha, prefix)
}

func (sar *stepActionRemote) actionPath() string {
	if sar.remoteAction != nil {
		return sar.remoteAction.Path
	}
	if action := newRemoteAction(sar.Step.Uses); action != nil {
		return action.Path
	}
	return ""
}

// actionDir gives the action a distinct destination under the job's act path.
func (sar *stepActionRemote) actionDir() string {
	name := safeFilename(sar.Step.Uses)
	if sar.selfSource != nil {
		name = sar.selfSource.actionDirectoryName(sar.remoteAction.Path, sar.selfInvocation)
	}
	return filepath.Join(sar.RunContext.ActionCacheDir(), name)
}

// rootedActionReader reads action files below actionDir/subPath without
// following symlinks out of actionDir.
func rootedActionReader(actionDir, subPath string) actionYamlReader {
	return func(filename string) (io.Reader, io.Closer, error) {
		root, err := os.OpenRoot(actionDir)
		if err != nil {
			return nil, nil, err
		}
		defer root.Close()
		f, err := root.Open(filepath.Join(filepath.FromSlash(subPath), filename))
		if err != nil {
			return nil, nil, err
		}
		return f, f, nil
	}
}

func (sar *stepActionRemote) readRemoteAction(ctx context.Context, actionDir string, reader actionYamlReader) error {
	writer := fileWriter(os.WriteFile)
	if sar.selfSource != nil {
		// An action reference must not create files in its source repository.
		writer = func(string, []byte, fs.FileMode) error { return fs.ErrNotExist }
	} else if info, statErr := os.Lstat(actionDir); statErr == nil && info.IsDir() {
		writer = rootedWriter(actionDir)
	}
	actionModel, err := sar.readAction(ctx, sar.Step, actionDir, sar.remoteAction.Path, reader, writer)
	if err != nil {
		return err
	}
	if err := validateRemoteActionPaths(actionModel, sar.remoteAction.Path); err != nil {
		return err
	}
	sar.action = actionModel
	return nil
}

func (sar *stepActionRemote) pre() common.Executor {
	sar.env = map[string]string{}

	return common.NewPipelineExecutor(
		sar.prepareActionExecutor(),
		runStepExecutor(sar, stepStagePre, runPreStep(sar)).If(hasPreStep(sar)).If(shouldRunPreStep(sar)))
}

func (sar *stepActionRemote) main() common.Executor {
	return common.NewPipelineExecutor(
		sar.prepareActionExecutor(),
		runStepExecutor(sar, stepStageMain, func(ctx context.Context) error {
			github := sar.getGithubContext(ctx)
			if sar.remoteAction.IsCheckout() && isLocalCheckout(github, sar.Step) && !sar.RunContext.Config.NoSkipCheckout {
				if sar.RunContext.Config.BindWorkdir {
					common.Logger(ctx).Debugf("Skipping local actions/checkout because you bound your workspace")
					return nil
				}
				eval := sar.RunContext.NewExpressionEvaluator(ctx)
				copyToPath := path.Join(sar.RunContext.JobContainer.ToContainerPath(sar.RunContext.Config.Workdir), eval.Interpolate(ctx, sar.Step.With["path"]))
				return sar.RunContext.JobContainer.CopyDir(copyToPath, sar.RunContext.Config.Workdir+string(filepath.Separator)+".", sar.RunContext.Config.UseGitIgnore)(ctx)
			}

			actionDir := sar.actionDir()

			return sar.runAction(sar, actionDir, sar.remoteAction)(ctx)
		}),
	)
}

func (sar *stepActionRemote) post() common.Executor {
	return runStepExecutor(sar, stepStagePost, runPostStep(sar)).If(hasPostStep(sar)).If(shouldRunPostStep(sar))
}

func (sar *stepActionRemote) getRunContext() *RunContext {
	return sar.RunContext
}

func (sar *stepActionRemote) getGithubContext(ctx context.Context) *model.GithubContext {
	ghc := sar.getRunContext().getGithubContext(ctx)

	// extend github context if we already have an initialized remoteAction
	remoteAction := sar.remoteAction
	if remoteAction != nil {
		if remoteAction.Org != "" && remoteAction.Repo != "" {
			ghc.ActionRepository = remoteAction.Org + "/" + remoteAction.Repo
		}
		ghc.ActionRef = remoteAction.Ref
	}

	return ghc
}

func (sar *stepActionRemote) getStepModel() *model.Step {
	return sar.Step
}

func (sar *stepActionRemote) getEnv() *map[string]string {
	return &sar.env
}

func (sar *stepActionRemote) getIfExpression(ctx context.Context, stage stepStage) string {
	switch stage {
	case stepStagePre:
		github := sar.getGithubContext(ctx)
		if sar.remoteAction.IsCheckout() && isLocalCheckout(github, sar.Step) && !sar.RunContext.Config.NoSkipCheckout {
			// skip local checkout pre step
			return "false"
		}
		return sar.action.Runs.PreIf
	case stepStageMain:
		return sar.Step.If.Value
	case stepStagePost:
		return sar.action.Runs.PostIf
	}
	return ""
}

func (sar *stepActionRemote) getActionModel() *model.Action {
	return sar.action
}

func (sar *stepActionRemote) getCompositeRunContext(ctx context.Context) *RunContext {
	if sar.compositeRunContext == nil {
		actionDir := sar.actionDir()
		actionLocation := path.Join(actionDir, sar.remoteAction.Path)
		_, containerActionDir := getContainerActionPaths(sar.getStepModel(), actionLocation, sar.RunContext)

		sar.compositeRunContext = newCompositeRunContext(ctx, sar.RunContext, sar, containerActionDir)
		source := sar.selfSource
		if source == nil {
			source = &repositorySource{
				repository: sar.remoteAction.Org + "/" + sar.remoteAction.Repo,
				cacheKey:   sar.cacheDir,
				sha:        sar.resolvedSha,
			}
			if sar.cacheDir == "" {
				source.directory = sar.actionDir()
				source.sha = sar.clonedSha
				if sar.clonedRevisionErr != nil {
					source.revisionErr = fmt.Errorf("find the cloned revision of action %s: %w", sar.Step.Uses, sar.clonedRevisionErr)
				}
			}
		}
		sar.compositeRunContext.source = source
		sar.compositeSteps = sar.compositeRunContext.compositeExecutor(sar.action)
	} else {
		// Re-evaluate environment here. For remote actions the environment
		// need to be re-created for every stage (pre, main, post) as there
		// might be required context changes (inputs/outputs) while the action
		// stages are executed. (e.g. the output of another action is the
		// input for this action during the main stage, but the env
		// was already created during the pre stage)
		env := evaluateCompositeInputAndEnv(ctx, sar.RunContext, sar)
		sar.compositeRunContext.Env = env
		sar.compositeRunContext.ExtraPath = sar.RunContext.ExtraPath
	}
	return sar.compositeRunContext
}

func (sar *stepActionRemote) getCompositeSteps() *compositeSteps {
	return sar.compositeSteps
}

type remoteAction struct {
	URL  string
	Org  string
	Repo string
	Path string
	Ref  string
}

func (ra *remoteAction) CloneURL() string {
	return fmt.Sprintf("%s/%s/%s", ra.URL, ra.Org, ra.Repo)
}

func (ra *remoteAction) IsCheckout() bool {
	if ra.Org == "actions" && ra.Repo == "checkout" {
		return true
	}
	return false
}

func newRemoteAction(action string) *remoteAction {
	// GitHub's document[^] describes:
	// > We strongly recommend that you include the version of
	// > the action you are using by specifying a Git ref, SHA, or Docker tag number.
	// Actually, the workflow stops if there is the uses directive that hasn't @ref.
	// [^]: https://docs.github.com/en/actions/reference/workflow-syntax-for-github-actions
	r := regexp.MustCompile(`^([^/@]+)/([^/@]+)(/([^@]*))?(@(.*))?$`)
	matches := r.FindStringSubmatch(action)
	if len(matches) < 7 || matches[6] == "" {
		return nil
	}
	if !isRepoSegment(matches[1]) || !isRepoSegment(matches[2]) || !isLocalActionPath(matches[4]) {
		return nil
	}
	return &remoteAction{
		Org:  matches[1],
		Repo: matches[2],
		Path: matches[4],
		Ref:  matches[6],
		URL:  "https://github.com",
	}
}

func isRepoSegment(s string) bool {
	return s != "." && s != ".." && !strings.Contains(s, `\`)
}

// isLocalActionPath reports whether p, a slash-separated path inside an action
// repository, stays inside that repository.
func isLocalActionPath(p string) bool {
	return p == "" || filepath.IsLocal(filepath.FromSlash(p))
}

// validateRemoteActionPaths rejects action files that resolve outside the
// action repository.
func validateRemoteActionPaths(action *model.Action, actionPath string) error {
	if action == nil {
		return nil
	}
	files := map[string]string{
		"runs.main": action.Runs.Main,
		"runs.pre":  action.Runs.Pre,
		"runs.post": action.Runs.Post,
	}
	if !strings.HasPrefix(action.Runs.Image, "docker://") {
		files["runs.image"] = action.Runs.Image
	}
	for key, file := range files {
		if file == "" {
			continue
		}
		// Action files are joined onto the action directory, so a leading slash
		// does not make them absolute.
		if !isLocalActionPath(path.Join(actionPath, strings.TrimLeft(file, "/"))) {
			return fmt.Errorf("%s %q resolves outside of the action repository", key, file)
		}
	}
	return nil
}

func safeFilename(s string) string {
	return strings.NewReplacer(
		`<`, "-",
		`>`, "-",
		`:`, "-",
		`"`, "-",
		`/`, "-",
		`\`, "-",
		`|`, "-",
		`?`, "-",
		`*`, "-",
	).Replace(s)
}
