package common

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCopyFilePreservesMode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")

	err := os.WriteFile(src, []byte("hello"), 0o644)
	assert.NoError(t, err)

	wantMode := os.FileMode(0o444)
	err = os.Chmod(src, wantMode)
	assert.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chmod(src, 0o644)
		_ = os.Chmod(dst, 0o644)
	})

	err = CopyFile(src, dst)
	assert.NoError(t, err)

	gotData, err := os.ReadFile(dst)
	assert.NoError(t, err)
	assert.Equal(t, []byte("hello"), gotData)

	dstInfo, err := os.Stat(dst)
	assert.NoError(t, err)
	assert.Zero(t, dstInfo.Mode()&0o200, "expected destination file to preserve read-only mode")
	if runtime.GOOS != "windows" {
		assert.Equal(t, wantMode, dstInfo.Mode().Perm())
	}
}
