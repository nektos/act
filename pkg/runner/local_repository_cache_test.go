package runner

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalRepositoryCacheWildcardRef(t *testing.T) {
	tests := []struct {
		name         string
		repositories map[string]string
		ref          string
		want         string
	}{
		{"URL wildcard", map[string]string{"https://github.com/org/repo@*": "wildcard"}, "v1", "wildcard"},
		{"path wildcard", map[string]string{"org/repo@*": "wildcard"}, "feature/test", "wildcard"},
		{"exact URL before wildcard", map[string]string{"https://github.com/org/repo@v1": "exact", "org/repo@*": "wildcard"}, "v1", "exact"},
		{"exact path before URL wildcard", map[string]string{"org/repo@v1": "exact", "https://github.com/org/repo@*": "wildcard"}, "v1", "exact"},
		{"URL wildcard before path wildcard", map[string]string{"https://github.com/org/repo@*": "url", "org/repo@*": "path"}, "v2", "url"},
		{"exact URL before exact path", map[string]string{"https://github.com/org/repo@v1": "url", "org/repo@v1": "path"}, "v1", "url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := &localRepositoryParent{}
			cache := &LocalRepositoryCache{Parent: parent, LocalRepositories: tt.repositories, CacheDirCache: map[string]string{}}
			ref, err := cache.Fetch(context.Background(), "cache", "https://github.com/org/repo", tt.ref, "token")
			require.NoError(t, err)
			assert.Equal(t, tt.ref, ref)
			assert.Equal(t, tt.want, cache.CacheDirCache["cache@"+tt.ref])
			assert.False(t, parent.called)
		})
	}
}

func TestLocalRepositoryCacheWildcardFallback(t *testing.T) {
	parent := &localRepositoryParent{}
	cache := &LocalRepositoryCache{Parent: parent, LocalRepositories: map[string]string{"org/other@*": "other", "org/repo@v1*": "partial"}, CacheDirCache: map[string]string{}}
	_, err := cache.Fetch(context.Background(), "cache", "https://github.com/org/repo", "v123", "token")
	require.ErrorIs(t, err, errLocalRepositoryParent)
	assert.True(t, parent.called)
	assert.Empty(t, cache.CacheDirCache)
	assert.Equal(t, []string{"cache", "https://github.com/org/repo", "v123", "token"}, parent.args)
}

func TestLocalRepositoryCacheWildcardArchive(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "action"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "action", "action.yml"), []byte("name: local action\n"), 0o600))
	parent := &localRepositoryParent{}
	cache := &LocalRepositoryCache{Parent: parent, LocalRepositories: map[string]string{"org/repo@*": dir}, CacheDirCache: map[string]string{}}
	for _, ref := range []string{"v1", "feature/test"} {
		resolved, err := cache.Fetch(context.Background(), "cache", "https://github.com/org/repo", ref, "")
		require.NoError(t, err)
		archive, err := cache.GetTarArchive(context.Background(), "cache", resolved, "action")
		require.NoError(t, err)
		reader := tar.NewReader(archive)
		header, err := reader.Next()
		require.NoError(t, err)
		assert.Equal(t, "action.yml", header.Name)
		contents, err := io.ReadAll(reader)
		require.NoError(t, err)
		assert.Equal(t, "name: local action\n", string(contents))
		require.NoError(t, archive.Close())
	}
	assert.False(t, parent.called)
}

var errLocalRepositoryParent = errors.New("parent fetch")

type localRepositoryParent struct {
	ActionCache
	called bool
	args   []string
}

func (p *localRepositoryParent) Fetch(_ context.Context, cacheDir, url, ref, token string) (string, error) {
	p.called = true
	p.args = []string{cacheDir, url, ref, token}
	return "", errLocalRepositoryParent
}
