package runner

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	config "github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/nektos/act/pkg/common"
)

type ActionCache interface {
	Fetch(ctx context.Context, cacheDir, url, ref, token string) (string, error)
	GetTarArchive(ctx context.Context, cacheDir, sha, includePrefix string) (io.ReadCloser, error)
}

type GoGitActionCache struct {
	Path string
}

func (c GoGitActionCache) Fetch(ctx context.Context, cacheDir, url, ref, token string) (string, error) {
	logger := common.Logger(ctx)

	gitPath := path.Join(c.Path, safeFilename(cacheDir)+".git")

	logger.Infof("GoGitActionCache fetch %s with ref %s at %s", url, ref, gitPath)

	gogitrepo, err := git.PlainInit(gitPath, true)
	if errors.Is(err, git.ErrRepositoryAlreadyExists) {
		logger.Debugf("GoGitActionCache cache hit %s with ref %s at %s", url, ref, gitPath)
		gogitrepo, err = git.PlainOpen(gitPath)
	}
	if err != nil {
		return "", fmt.Errorf("GoGitActionCache failed to open bare git %s with ref %s at %s: %w", url, ref, gitPath, err)
	}
	tmpBranch := make([]byte, 12)
	if _, err := rand.Read(tmpBranch); err != nil {
		return "", fmt.Errorf("GoGitActionCache failed to generate random tmp branch %s with ref %s at %s: %w", url, ref, gitPath, err)
	}
	branchName := hex.EncodeToString(tmpBranch)

	var auth transport.AuthMethod
	if token != "" {
		auth = &http.BasicAuth{
			Username: "token",
			Password: token,
		}
	}
	remote, err := gogitrepo.CreateRemoteAnonymous(&config.RemoteConfig{
		Name: "anonymous",
		URLs: []string{
			url,
		},
	})
	if err != nil {
		return "", fmt.Errorf("GoGitActionCache failed to create remote %s with ref %s at %s: %w", url, ref, gitPath, err)
	}
	defer func() {
		_ = gogitrepo.DeleteBranch(branchName)
	}()
	if err := remote.FetchContext(ctx, &git.FetchOptions{
		RefSpecs: []config.RefSpec{
			config.RefSpec(ref + ":" + branchName),
		},
		Auth:  auth,
		Force: true,
		Depth: 1,
	}); err != nil {
		return "", fmt.Errorf("GoGitActionCache failed to fetch %s with ref %s at %s: %w", url, ref, gitPath, err)
	}
	hash, err := gogitrepo.ResolveRevision(plumbing.Revision(branchName))
	if err != nil {
		return "", fmt.Errorf("GoGitActionCache failed to resolve sha %s with ref %s at %s: %w", url, ref, gitPath, err)
	}
	logger.Infof("GoGitActionCache fetch %s with ref %s at %s resolved to %s", url, ref, gitPath, hash.String())
	return hash.String(), nil
}

type GitFileInfo struct {
	name    string
	size    int64
	modTime time.Time
	isDir   bool
	mode    fs.FileMode
}

// IsDir implements fs.FileInfo.
func (g *GitFileInfo) IsDir() bool {
	return g.isDir
}

// ModTime implements fs.FileInfo.
func (g *GitFileInfo) ModTime() time.Time {
	return g.modTime
}

// Mode implements fs.FileInfo.
func (g *GitFileInfo) Mode() fs.FileMode {
	return g.mode
}

// Name implements fs.FileInfo.
func (g *GitFileInfo) Name() string {
	return g.name
}

// Size implements fs.FileInfo.
func (g *GitFileInfo) Size() int64 {
	return g.size
}

// Sys implements fs.FileInfo.
func (g *GitFileInfo) Sys() any {
	return nil
}

func (c GoGitActionCache) GetTarArchive(ctx context.Context, cacheDir, sha, includePrefix string) (io.ReadCloser, error) {
	logger := common.Logger(ctx)

	gitPath := path.Join(c.Path, safeFilename(cacheDir)+".git")

	logger.Infof("GoGitActionCache get content %s with sha %s subpath '%s' at %s", cacheDir, sha, includePrefix, gitPath)

	gogitrepo, err := git.PlainOpen(gitPath)
	if err != nil {
		return nil, fmt.Errorf("GoGitActionCache failed to open bare git %s with sha %s subpath '%s' at %s: %w", cacheDir, sha, includePrefix, gitPath, err)
	}
	return gitCommitArchive(ctx, gogitrepo, sha, includePrefix)
}

func gitCommitArchive(ctx context.Context, repo *git.Repository, sha, includePrefix string) (io.ReadCloser, error) {
	commit, err := repo.CommitObject(plumbing.NewHash(sha))
	if err != nil {
		return nil, fmt.Errorf("failed to get commit at %s for path %q: %w", sha, includePrefix, err)
	}
	t, err := commit.Tree()
	if err != nil {
		return nil, fmt.Errorf("failed to open git tree at %s for path %q: %w", sha, includePrefix, err)
	}
	prefix := path.Clean(includePrefix)
	if !isLocalActionPath(prefix) || strings.Contains(prefix, `\`) {
		return nil, fmt.Errorf("archive path %q is outside the repository", includePrefix)
	}
	archive := gitArchive{repo: repo, tree: t}
	finished := make(chan struct{})
	reader, writer := io.Pipe()
	go func() {
		select {
		case <-ctx.Done():
			_ = writer.CloseWithError(ctx.Err())
		case <-finished:
		}
	}()
	go func() {
		defer close(finished)
		tw := tar.NewWriter(writer)
		err := archive.write(ctx, tw, prefix)
		if err == nil {
			err = tw.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("archive path %q at %s: %w", prefix, sha, err)
		}
		_ = writer.CloseWithError(err)
	}()
	return reader, nil
}

type gitArchive struct {
	repo *git.Repository
	tree *object.Tree
}

func (a gitArchive) write(ctx context.Context, tw *tar.Writer, prefix string) error {
	source, entry, err := a.resolve(ctx, prefix)
	if err != nil {
		return err
	}
	if entry.Mode == filemode.Dir {
		return a.writeTree(ctx, tw, entry.Hash, source, ".", 0)
	}
	file, err := a.tree.TreeEntryFile(entry)
	if err != nil {
		return err
	}
	return a.writeFile(ctx, tw, source, prefix, file, 0)
}

// resolve follows symlinks in every component before selecting a file or tree.
func (a gitArchive) resolve(ctx context.Context, name string) (string, *object.TreeEntry, error) {
	for depth := 0; depth <= maxSymlinkDepth; depth++ {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if name == "." {
			return name, &object.TreeEntry{Mode: filemode.Dir, Hash: a.tree.Hash}, nil
		}
		entry, link, err := a.findEntry(name)
		if err != nil {
			return "", nil, err
		}
		if link == "" {
			return name, entry, nil
		}
		target, err := a.linkTarget(link, entry)
		if err != nil {
			return "", nil, err
		}
		name = path.Join(target, strings.TrimPrefix(name, link))
	}
	return "", nil, fmt.Errorf("max depth %d of symlinks exceeded while resolving %q", maxSymlinkDepth, name)
}

func (a gitArchive) findEntry(name string) (*object.TreeEntry, string, error) {
	var prefix string
	for part := range strings.SplitSeq(name, "/") {
		prefix = path.Join(prefix, part)
		entry, err := a.tree.FindEntry(prefix)
		if errors.Is(err, object.ErrEntryNotFound) || errors.Is(err, object.ErrDirectoryNotFound) {
			return nil, "", fs.ErrNotExist
		}
		if err != nil {
			return nil, "", err
		}
		if entry.Mode == filemode.Symlink {
			return entry, prefix, nil
		}
		if prefix == name {
			return entry, "", nil
		}
		if entry.Mode != filemode.Dir {
			return nil, "", fs.ErrNotExist
		}
	}
	return nil, "", fs.ErrNotExist
}

func (a gitArchive) linkTarget(name string, entry *object.TreeEntry) (string, error) {
	file, err := a.tree.TreeEntryFile(entry)
	if err != nil {
		return "", err
	}
	target, err := file.Contents()
	if err != nil {
		return "", err
	}
	return gitArchiveLinkTarget(name, target)
}

var errArchiveSymlinkOutside = errors.New("symlink target is outside the archive root")

func gitArchiveLinkTarget(name, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("invalid empty symlink target for %q", name)
	}
	if path.IsAbs(target) || strings.Contains(target, `\`) {
		return "", fmt.Errorf("%w: %q for %q", errArchiveSymlinkOutside, target, name)
	}
	resolved, err := symlinkJoin(name, target, ".")
	if err != nil {
		return "", fmt.Errorf("%w: %w", errArchiveSymlinkOutside, err)
	}
	return resolved, nil
}

func (a gitArchive) writeTree(ctx context.Context, tw *tar.Writer, hash plumbing.Hash, source, dest string, links int) error {
	tree, err := a.repo.TreeObject(hash)
	if err != nil {
		return err
	}
	return tree.Files().ForEach(func(file *object.File) error {
		err := a.writeFile(ctx, tw, path.Join(source, file.Name), path.Join(dest, file.Name), file, links)
		// Skip escaping links found while staging a directory. A direct
		// lookup still rejects the link while resolving the requested path.
		if errors.Is(err, errArchiveSymlinkOutside) {
			return nil
		}
		return err
	})
}

func (a gitArchive) writeFile(ctx context.Context, tw *tar.Writer, source, dest string, file *object.File, links int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if file.Mode != filemode.Symlink {
		return writeGitArchiveFile(tw, dest, file, "")
	}
	if links >= maxSymlinkDepth {
		return fmt.Errorf("max depth %d of symlinks exceeded while archiving %q", maxSymlinkDepth, dest)
	}
	link, err := file.Contents()
	if err != nil {
		return err
	}
	target, err := gitArchiveLinkTarget(source, link)
	if err != nil {
		return err
	}
	resolved, entry, err := a.resolve(ctx, target)
	if errors.Is(err, fs.ErrNotExist) {
		// Preserve dangling links in a directory archive. A direct lookup
		// of a dangling link still reports the target as missing.
		if _, err := gitArchiveLinkTarget(dest, link); err != nil {
			return err
		}
		return writeGitArchiveFile(tw, dest, file, link)
	}
	if err != nil {
		return err
	}
	if entry.Mode == filemode.Dir {
		return a.writeTree(ctx, tw, entry.Hash, resolved, dest, links+1)
	}
	targetFile, err := a.tree.TreeEntryFile(entry)
	if err != nil {
		return err
	}
	return writeGitArchiveFile(tw, dest, targetFile, "")
}

func writeGitArchiveFile(tw *tar.Writer, name string, file *object.File, link string) error {
	mode, err := file.Mode.ToOSFileMode()
	if err != nil {
		return err
	}
	header, err := tar.FileInfoHeader(&GitFileInfo{name: name, mode: mode, size: file.Size}, link)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(header); err != nil || link != "" {
		return err
	}
	reader, err := file.Reader()
	if err != nil {
		return err
	}
	defer reader.Close()
	_, err = io.Copy(tw, reader)
	return err
}
