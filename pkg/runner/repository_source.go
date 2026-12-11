package runner

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"

	gogit "github.com/go-git/go-git/v5"

	"github.com/nektos/act/pkg/common/git"
)

// repositorySource identifies the checkout or cached commit that supplied
// a workflow or action. The job's workspace still belongs to the caller.
type repositorySource struct {
	directory   string
	repository  string
	cacheKey    string
	sha         string
	revisionErr error
}

func (s repositorySource) actionDirectoryName(actionPath, invocation string) string {
	return fmt.Sprintf("self-%x", sha256.Sum256([]byte(s.directory+"\x00"+s.cacheKey+"\x00"+s.sha+"\x00"+actionPath+"\x00"+invocation)))
}

func (s repositorySource) archive(ctx context.Context, cache ActionCache, prefix string) (io.ReadCloser, error) {
	if s.cacheKey != "" {
		return cache.GetTarArchive(ctx, s.cacheKey, s.sha, prefix)
	}
	repo, err := gogit.PlainOpenWithOptions(s.directory, &gogit.PlainOpenOptions{
		DetectDotGit:          true,
		EnableDotGitCommonDir: true,
	})
	if err != nil {
		return nil, err
	}
	return gitCommitArchive(ctx, repo, s.sha, prefix)
}

func (rc *RunContext) selfRepository(ctx context.Context) (*repositorySource, error) {
	if rc.source != nil {
		if rc.source.revisionErr != nil {
			return nil, rc.source.revisionErr
		}
		if rc.source.sha == "" {
			return nil, fmt.Errorf("could not resolve the commit for self-repository reference in %s", rc.source.repository)
		}
		return rc.source, nil
	}
	// The working tree supplies the top-level workflow. Its self references
	// use the checked-out commit, independently of event SHA overrides.
	_, sha, err := git.FindGitRevision(ctx, rc.Config.Workdir)
	if err != nil {
		return nil, fmt.Errorf("could not resolve the commit for self-repository reference in %s: %w", rc.Config.Workdir, err)
	}
	github := rc.getGithubContext(ctx)
	return &repositorySource{directory: rc.Config.Workdir, repository: github.Repository, sha: sha}, nil
}
