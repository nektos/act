package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"testing"
	"testing/iotest"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nektos/act/pkg/model"
)

//nolint:gosec
func TestActionCache(t *testing.T) {
	shardSkip(t)
	a := assert.New(t)
	cache := &GoGitActionCache{
		Path: os.TempDir(),
	}
	ctx := context.Background()
	cacheDir := "nektos/act-test-actions"
	repo := "https://github.com/nektos/act-test-actions"
	refs := []struct {
		Name     string
		CacheDir string
		Repo     string
		Ref      string
	}{
		{
			Name:     "Fetch Branch Name",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "main",
		},
		{
			Name:     "Fetch Branch Name Absolutely",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "refs/heads/main",
		},
		{
			Name:     "Fetch HEAD",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "HEAD",
		},
		{
			Name:     "Fetch Sha",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "de984ca37e4df4cb9fd9256435a3b82c4a2662b1",
		},
	}
	for _, c := range refs {
		t.Run(c.Name, func(_ *testing.T) {
			sha, err := cache.Fetch(ctx, c.CacheDir, c.Repo, c.Ref, "")
			if !a.NoError(err) || !a.NotEmpty(sha) {
				return
			}
			atar, err := cache.GetTarArchive(ctx, c.CacheDir, sha, "js")
			if !a.NoError(err) || !a.NotNil(atar) {
				return
			}
			mytar := tar.NewReader(atar)
			th, err := mytar.Next()
			if !a.NoError(err) || !a.NotEqual(0, th.Size) {
				return
			}
			buf := &bytes.Buffer{}
			// G110: Potential DoS vulnerability via decompression bomb (gosec)
			_, err = io.Copy(buf, mytar)
			a.NoError(err)
			str := buf.String()
			a.NotEmpty(str)
		})
	}
}

func TestActionCacheFailures(t *testing.T) {
	shardSkip(t)
	a := assert.New(t)
	cache := &GoGitActionCache{
		Path: os.TempDir(),
	}
	ctx := context.Background()
	cacheDir := "nektos/act-test-actions"
	repo := "https://github.com/nektos/act-test-actions-not-exist"
	repoExist := "https://github.com/nektos/act-test-actions"
	refs := []struct {
		Name     string
		CacheDir string
		Repo     string
		Ref      string
	}{
		{
			Name:     "Fetch Branch Name",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "main",
		},
		{
			Name:     "Fetch Branch Name Absolutely",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "refs/heads/main",
		},
		{
			Name:     "Fetch HEAD",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "HEAD",
		},
		{
			Name:     "Fetch Sha",
			CacheDir: cacheDir,
			Repo:     repo,
			Ref:      "de984ca37e4df4cb9fd9256435a3b82c4a2662b1",
		},
		{
			Name:     "Fetch Branch Name no existing",
			CacheDir: cacheDir,
			Repo:     repoExist,
			Ref:      "main2",
		},
		{
			Name:     "Fetch Branch Name Absolutely no existing",
			CacheDir: cacheDir,
			Repo:     repoExist,
			Ref:      "refs/heads/main2",
		},
		{
			Name:     "Fetch Sha no existing",
			CacheDir: cacheDir,
			Repo:     repoExist,
			Ref:      "de984ca37e4df4cb9fd9256435a3b82c4a2662b2",
		},
	}
	for _, c := range refs {
		t.Run(c.Name, func(t *testing.T) {
			_, err := cache.Fetch(ctx, c.CacheDir, c.Repo, c.Ref, "")
			t.Logf("%s\n", err)
			if !a.Error(err) {
				return
			}
		})
	}
}

func TestGitCommitArchiveSymlinks(t *testing.T) {
	shardSkip(t)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()
	require.NoError(t, root.Mkdir("real", 0o755))
	require.NoError(t, root.WriteFile("real/action.yml", []byte("name: example\n"), 0o600))
	require.NoError(t, root.WriteFile("real/value.txt", []byte("pinned"), 0o600))

	// Record ordinary files as symlinks in the Git index so this fixture
	// works even on Windows hosts without filesystem symlink privileges.
	links := map[string]string{
		"alias":               "real",
		"indirect":            "alias",
		"manual.html":         "unbuilt-manual.html",
		"outside-link":        "../outside.txt",
		"outside-chain":       "outside-link",
		"real/outside-link":   "../../outside.txt",
		"real/file-link":      "value.txt",
		"real/generated-link": "generated.txt",
	}
	for name, target := range links {
		require.NoError(t, root.WriteFile(name, []byte(target), 0o600))
	}
	repo, err := gogit.PlainInit(dir, false)
	require.NoError(t, err)
	worktree, err := repo.Worktree()
	require.NoError(t, err)
	_, err = worktree.Add(".")
	require.NoError(t, err)
	index, err := repo.Storer.Index()
	require.NoError(t, err)
	for _, entry := range index.Entries {
		if _, ok := links[entry.Name]; ok {
			entry.Mode = filemode.Symlink
		}
	}
	require.NoError(t, repo.Storer.SetIndex(index))
	sha, err := worktree.Commit("Commit archive fixtures", &gogit.CommitOptions{
		Author: &object.Signature{Name: "Act test", Email: "act@example.test", When: time.Now()},
	})
	require.NoError(t, err)

	type archiveEntry struct {
		content string
		target  string
	}
	cases := []struct {
		name, prefix string
		want         map[string]archiveEntry
		skipped      []string
	}{
		{"whole repository", "", map[string]archiveEntry{
			"alias/action.yml":     {content: "name: example\n"},
			"alias/file-link":      {content: "pinned"},
			"alias/generated-link": {target: "generated.txt"},
			"indirect/value.txt":   {content: "pinned"},
			"manual.html":          {target: "unbuilt-manual.html"},
			"real/generated-link":  {target: "generated.txt"},
		}, []string{"outside-link", "outside-chain", "alias/outside-link", "indirect/outside-link", "real/outside-link"}},
		{"aliased action metadata", "indirect/action.yml", map[string]archiveEntry{
			"indirect/action.yml": {content: "name: example\n"},
		}, nil},
		{"aliased directory", "alias", map[string]archiveEntry{
			"action.yml":     {content: "name: example\n"},
			"file-link":      {content: "pinned"},
			"generated-link": {target: "generated.txt"},
		}, []string{"outside-link"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			archive, err := gitCommitArchive(t.Context(), repo, sha.String(), tc.prefix)
			require.NoError(t, err)
			defer archive.Close()
			reader := tar.NewReader(archive)
			found := make(map[string]archiveEntry)
			for {
				header, err := reader.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				require.NoError(t, err)
				content, err := io.ReadAll(io.LimitReader(reader, 1024))
				require.NoError(t, err)
				if header.Linkname != "" {
					require.Equal(t, byte(tar.TypeSymlink), header.Typeflag)
				}
				found[header.Name] = archiveEntry{content: string(content), target: header.Linkname}
			}
			for name, entry := range tc.want {
				assert.Contains(t, found, name)
				assert.Equal(t, entry, found[name], name)
			}
			for _, name := range tc.skipped {
				assert.NotContains(t, found, name)
			}
		})
	}
	for _, lookup := range []string{"outside-link", "outside-chain", "outside-link/action.yml", "alias/outside-link"} {
		t.Run("reject direct lookup of "+lookup, func(t *testing.T) {
			archive, err := gitCommitArchive(t.Context(), repo, sha.String(), lookup)
			require.NoError(t, err)
			defer archive.Close()
			_, err = tar.NewReader(archive).Next()
			require.ErrorIs(t, err, errArchiveSymlinkOutside)
		})
	}
	t.Run("dangling link requested directly", func(t *testing.T) {
		archive, err := gitCommitArchive(t.Context(), repo, sha.String(), "alias/generated-link")
		require.NoError(t, err)
		defer archive.Close()
		_, err = tar.NewReader(archive).Next()
		require.ErrorIs(t, err, fs.ErrNotExist)
	})
}

type metadataArchiveCache struct {
	ActionCache
	body    []byte
	err     error
	readErr error
}

func (c metadataArchiveCache) GetTarArchive(context.Context, string, string, string) (io.ReadCloser, error) {
	if c.err != nil {
		return nil, c.err
	}
	var reader io.Reader = bytes.NewReader(c.body)
	if c.readErr != nil {
		reader = io.MultiReader(reader, iotest.ErrReader(c.readErr))
	}
	return io.NopCloser(reader), nil
}

func TestSelfRepositoryArchiveErrors(t *testing.T) {
	shardSkip(t)
	objectErr := errors.New("cannot read Git object")
	objectEOF := fmt.Errorf("object read ended early: %w", io.EOF)
	source := &repositorySource{repository: "example/shared", cacheKey: "example/shared", sha: "pinned"}
	cases := []struct {
		name  string
		cache metadataArchiveCache
		want  error
	}{
		{"missing metadata", metadataArchiveCache{}, fs.ErrNotExist},
		{"Git object failure", metadataArchiveCache{err: objectErr}, objectErr},
		{"Git object stream failure", metadataArchiveCache{readErr: objectEOF}, objectEOF},
		{"truncated archive", metadataArchiveCache{body: []byte("incomplete header")}, io.ErrUnexpectedEOF},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			step := &stepActionRemote{
				Step:         &model.Step{Uses: "$/helper"},
				RunContext:   &RunContext{Config: &Config{ActionCache: tc.cache}},
				remoteAction: &remoteAction{Path: "helper"},
				selfSource:   source,
			}
			_, _, err := step.cachedActionReader(t.Context())("action.yml")
			require.ErrorIs(t, err, tc.want)
			if !errors.Is(err, fs.ErrNotExist) {
				require.ErrorContains(t, err, "helper/action.yml")
			}
		})
	}

	_, err := repositoryWorkflowPlanner(t.Context(), metadataArchiveCache{}, source, ".github/workflows/called.yml")
	require.ErrorIs(t, err, io.EOF)
	require.ErrorContains(t, err, ".github/workflows/called.yml")
	require.ErrorContains(t, err, "pinned")

	rc := &RunContext{source: &repositorySource{repository: "example/shared", revisionErr: objectErr}}
	_, err = rc.selfRepository(t.Context())
	require.ErrorIs(t, err, objectErr)
}
