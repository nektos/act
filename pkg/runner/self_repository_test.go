package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/require"

	"github.com/nektos/act/pkg/common/git"
	"github.com/nektos/act/pkg/model"
)

func testSelfRepositoryReferencesAcrossRepositories(t *testing.T) {
	fixtures := filepath.Join(workdir, "self-repository")
	callerDir := t.TempDir()
	calledDir := t.TempDir()
	require.NoError(t, os.CopyFS(callerDir, os.DirFS(filepath.Join(fixtures, "caller"))))
	require.NoError(t, os.CopyFS(callerDir, os.DirFS(filepath.Join(fixtures, "decoy"))))
	require.NoError(t, os.CopyFS(calledDir, os.DirFS(filepath.Join(fixtures, "called"))))

	callerRepo, err := gogit.PlainInit(callerDir, false)
	require.NoError(t, err)
	_, err = callerRepo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{"https://github.com/example/caller"}})
	require.NoError(t, err)
	callerTree, err := callerRepo.Worktree()
	require.NoError(t, err)
	calledRepo, err := gogit.PlainInit(calledDir, false)
	require.NoError(t, err)
	calledTree, err := calledRepo.Worktree()
	require.NoError(t, err)

	// Fixture repositories may contain symlinks to outputs that do not exist
	// until a build. Windows may require extra privileges to make a symlink.
	if runtime.GOOS != "windows" {
		root, err := os.OpenRoot(calledDir)
		require.NoError(t, err)
		defer root.Close()
		require.NoError(t, root.Symlink("generated-manual.html", "manual.html"))
		require.NoError(t, root.Symlink("../generated-manual.html", "external-manual.html"))
		require.NoError(t, root.Rename(".github/actions/helper", ".github/actions/real-helper"))
		require.NoError(t, root.Symlink("real-helper", ".github/actions/helper"))
		require.NoError(t, root.Symlink("generated.txt", ".github/actions/real-helper/generated-link"))
	}
	pinned := commitSelfRepositoryFixture(t, calledTree, "Pinned workflow and action")
	_, err = calledRepo.CreateTag("pinned", plumbing.NewHash(pinned), nil)
	require.NoError(t, err)

	// The decoys make either the latest remote commit or the caller's
	// matching paths fail if the runner selects them.
	decoys := []string{
		".github/workflows/nested.yml",
		".github/actions/helper/action.yml",
	}
	installDecoys := func(t *testing.T, dir string) {
		t.Helper()
		root, err := os.OpenRoot(dir)
		require.NoError(t, err)
		defer root.Close()
		for _, name := range decoys {
			data, err := os.ReadFile(filepath.Join(fixtures, "decoy", name))
			require.NoError(t, err)
			require.NoError(t, root.WriteFile(name, data, 0o600))
		}
	}
	installDecoys(t, calledDir)
	commitSelfRepositoryFixture(t, calledTree, "Advance the remote branch")

	const callerWorkflow = ".github/workflows/caller.yml"
	root, err := os.OpenRoot(callerDir)
	require.NoError(t, err)
	defer root.Close()
	body, err := root.ReadFile(callerWorkflow)
	require.NoError(t, err)
	require.Equal(t, 1, bytes.Count(body, []byte("PINNED_COMMIT")))
	require.NoError(t, root.WriteFile(callerWorkflow, bytes.ReplaceAll(body, []byte("PINNED_COMMIT"), []byte(pinned)), 0o600))
	commitSelfRepositoryFixture(t, callerTree, "Call the pinned workflow")

	for _, useCache := range []bool{false, true} {
		name := "clone"
		if useCache {
			name = "archive"
		}
		t.Run(name, func(t *testing.T) {
			cacheDir := t.TempDir()
			config := &Config{
				Workdir:        callerDir,
				EventName:      "push",
				GitHubInstance: "github.com",
				ActionCacheDir: cacheDir,
				Platforms:      map[string]string{"self-hosted": "-self-hosted"},
			}
			if useCache {
				config.ActionCache = localGitActionCache{
					GoGitActionCache: GoGitActionCache{Path: cacheDir},
					repository:       calledDir,
					pinned:           pinned,
				}
			} else {
				// Populate the regular workflow clone from local Git so this
				// test exercises checkout resolution with no network access.
				cloneDir := filepath.Join(cacheDir, "example-shared@"+pinned)
				clone := git.NewGitCloneExecutor(git.NewGitCloneExecutorInput{
					URL: calledDir,
					Ref: pinned,
					Dir: cloneDir,
				})
				require.NoError(t, clone(t.Context()))
				installDecoys(t, cloneDir)
			}

			runSelfRepositoryWorkflow(t, config, callerWorkflow)
		})
	}
}

func testLocalSelfRepositoryAction(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("the action lifecycle fixture requires Node.js")
	}

	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join(workdir, "self-repository", "top-level"))))
	repo, err := gogit.PlainInit(dir, false)
	require.NoError(t, err)
	tree, err := repo.Worktree()
	require.NoError(t, err)
	commitSelfRepositoryFixture(t, tree, "Commit top-level action")
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.WriteFile("untracked.txt", []byte("local only"), 0o600))
	require.NoError(t, root.WriteFile("tracked.txt", []byte("working tree edit"), 0o600))

	runSelfRepositoryWorkflow(t, &Config{
		Workdir:        dir,
		EventName:      "push",
		GitHubInstance: "github.com",
		ActionCacheDir: filepath.Join(dir, "action-cache"),
		Platforms:      map[string]string{"self-hosted": "-self-hosted"},
	}, ".github/workflows/push.yml")
}

func commitSelfRepositoryFixture(t *testing.T, tree *gogit.Worktree, message string) string {
	t.Helper()
	_, err := tree.Add(".")
	require.NoError(t, err)
	sha, err := tree.Commit(message, &gogit.CommitOptions{
		Author: &object.Signature{Name: "Act test", Email: "act@example.test", When: time.Now()},
	})
	require.NoError(t, err)
	return sha.String()
}

func runSelfRepositoryWorkflow(t *testing.T, config *Config, workflow string) {
	t.Helper()
	planner, err := model.NewWorkflowPlanner(filepath.Join(config.Workdir, workflow), true, false)
	require.NoError(t, err)
	plan, err := planner.PlanEvent("push")
	require.NoError(t, err)
	runner, err := New(config)
	require.NoError(t, err)
	require.NoError(t, runner.NewPlanExecutor(plan)(t.Context()))
}

// localGitActionCache uses the real archive cache with a local Git remote.
type localGitActionCache struct {
	GoGitActionCache
	repository string
	pinned     string
}

func (c localGitActionCache) Fetch(ctx context.Context, cacheKey, url, ref, token string) (string, error) {
	if url != "https://github.com/example/shared" || ref != c.pinned {
		return "", fmt.Errorf("unexpected Git remote %q at %q", url, ref)
	}
	// The local upload-pack does not advertise exact SHA fetches.
	return c.GoGitActionCache.Fetch(ctx, cacheKey, c.repository, "refs/tags/pinned", token)
}
