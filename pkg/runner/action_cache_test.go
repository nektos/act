package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestGoGitActionCacheDirectorySymlink(t *testing.T) {
	cacheRoot := t.TempDir()
	cacheDir := "local/dir-symlink-action"
	gitPath := filepath.Join(cacheRoot, safeFilename(cacheDir)+".git")

	repo, err := git.PlainInit(gitPath, false)
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)

	// Create a real directory with nested files and a directory symlink pointing to it.
	targetDir := filepath.Join(gitPath, "shared", "sub")
	require.NoError(t, os.MkdirAll(targetDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(gitPath, "shared", "hello.txt"), []byte("hello"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(targetDir, "nested.txt"), []byte("nested"), 0o600))

	// Create symlink inside action subpath pointing to ../shared.
	actionDir := filepath.Join(gitPath, "myaction")
	require.NoError(t, os.MkdirAll(actionDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(actionDir, "action.yml"), []byte("name: test\n"), 0o600))
	require.NoError(t, os.Symlink("../shared", filepath.Join(actionDir, "linked")))

	_, err = wt.Add(".")
	require.NoError(t, err)

	// Verify go-git recorded the symlink with filemode.Symlink.
	commitHash, err := wt.Commit("add dir symlink", &git.CommitOptions{
		Author: &object.Signature{Name: "test", Email: "test@example.com", When: time.Now()},
	})
	require.NoError(t, err)

	commitObj, err := repo.CommitObject(commitHash)
	require.NoError(t, err)
	treeObj, err := commitObj.Tree()
	require.NoError(t, err)
	linkEntry, err := treeObj.FindEntry("myaction/linked")
	require.NoError(t, err)
	require.Equal(t, filemode.Symlink, linkEntry.Mode)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cache := &GoGitActionCache{Path: cacheRoot}
	rc, err := cache.GetTarArchive(ctx, cacheDir, commitHash.String(), "myaction")
	require.NoError(t, err)
	defer rc.Close()

	got := map[string]string{}
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(tr)
		require.NoError(t, err)
		got[hdr.Name] = string(data)
	}

	assert.Equal(t, map[string]string{
		"action.yml":            "name: test\n",
		"linked/hello.txt":      "hello",
		"linked/sub/nested.txt": "nested",
	}, got)
}

func TestGoGitActionCacheSymlinkCycle(t *testing.T) {
	cacheRoot := t.TempDir()
	cacheDir := "local/cycle-symlink-action"
	gitPath := filepath.Join(cacheRoot, safeFilename(cacheDir)+".git")

	repo, err := git.PlainInit(gitPath, false)
	require.NoError(t, err)
	wt, err := repo.Worktree()
	require.NoError(t, err)

	actionDir := filepath.Join(gitPath, "myaction")
	require.NoError(t, os.MkdirAll(actionDir, 0o750))
	require.NoError(t, os.Symlink("b", filepath.Join(actionDir, "a")))
	require.NoError(t, os.Symlink("a", filepath.Join(actionDir, "b")))

	_, err = wt.Add(".")
	require.NoError(t, err)
	commitHash, err := wt.Commit("add symlink cycle", &git.CommitOptions{
		Author: &object.Signature{Name: "test", Email: "test@example.com", When: time.Now()},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cache := &GoGitActionCache{Path: cacheRoot}
	rc, err := cache.GetTarArchive(ctx, cacheDir, commitHash.String(), "myaction")
	require.NoError(t, err)
	defer rc.Close()

	tr := tar.NewReader(rc)
	_, err = tr.Next()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many levels of symbolic links")
}
