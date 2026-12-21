//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mkfifo makes a named pipe. A reader of it blocks until a writer opens it,
// so the cleanup opens one to release any stuck goroutine.
func mkfifo(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, syscall.Mkfifo(path, 0o600))
	t.Cleanup(func() {
		if f, err := os.OpenFile(path, os.O_RDWR, 0); err == nil { //nolint:gosec // A path made by this test.
			_ = f.Close()
		}
	})
}

// within fails the test when fn doesn't return in time.
func within(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked: a named pipe must be refused without opening it")
	}
}

func TestLoad_refusesPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	mkfifo(t, path)
	within(t, func() {
		_, err := Load(path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a regular file")
	})
}

func TestSite_ReadNotes_refusesPipe(t *testing.T) {
	s, dir := notesSite(t, "n.md")
	mkfifo(t, filepath.Join(dir, "n.md"))
	within(t, func() {
		_, err := s.ReadNotes()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a regular file")
	})
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.Chmod(path, mode)) //nolint:gosec // Setting up a test directory.
}

func TestLoad_refusesDirectoryOthersCanWrite(t *testing.T) {
	path := writeConfig(t, minimalSite)
	dir := filepath.Dir(path)

	chmod(t, dir, 0o777)
	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "chmod o-w "+dir)

	chmod(t, dir, os.ModeSticky|0o777)
	_, err = Load(path)
	require.NoError(t, err, "the sticky bit protects the file from other users")

	chmod(t, dir, 0o770)
	_, err = Load(path)
	require.NoError(t, err, "a group-writable directory is allowed")

	chmod(t, dir, 0o700)
}

func TestLoad_symlinkedConfig(t *testing.T) {
	realDir := t.TempDir()
	realPath := filepath.Join(realDir, "config.yaml")
	require.NoError(t, os.WriteFile(realPath, []byte(minimalSite+"    notes: n.md\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(realDir, "n.md"), []byte("dotfile notes"), 0o600))

	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "config.yaml")
	require.NoError(t, os.Symlink(realPath, link))

	t.Run("notes are relative to the real file", func(t *testing.T) {
		cfg, err := Load(link)
		require.NoError(t, err)
		s, err := cfg.Site("demo")
		require.NoError(t, err)
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Equal(t, "dotfile notes", got)
	})
	t.Run("permissions of the real file are checked", func(t *testing.T) {
		chmod(t, realPath, 0o666)
		_, err := Load(link)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod go-w")
		chmod(t, realPath, 0o600)
	})
	t.Run("the real directory is checked", func(t *testing.T) {
		chmod(t, realDir, 0o777)
		defer chmod(t, realDir, 0o700)
		_, err := Load(link)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod o-w")
	})
	t.Run("the directory that holds the link is checked", func(t *testing.T) {
		chmod(t, linkDir, 0o777)
		defer chmod(t, linkDir, 0o700)
		_, err := Load(link)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod o-w "+linkDir)
	})
}
