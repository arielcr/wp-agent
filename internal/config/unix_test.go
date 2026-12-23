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
		_, err := Load(Options{Explicit: path})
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
	_, err := Load(Options{Explicit: path})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "chmod o-w "+dir)

	chmod(t, dir, os.ModeSticky|0o777)
	_, err = Load(Options{Explicit: path})
	require.NoError(t, err, "the sticky bit protects the file from other users")

	chmod(t, dir, 0o770)
	_, err = Load(Options{Explicit: path})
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
		cfg, err := Load(Options{Explicit: link})
		require.NoError(t, err)
		s, err := cfg.Site("demo")
		require.NoError(t, err)
		got, err := s.ReadNotes()
		require.NoError(t, err)
		assert.Equal(t, "dotfile notes", got)
	})
	t.Run("permissions of the real file are checked", func(t *testing.T) {
		chmod(t, realPath, 0o666)
		_, err := Load(Options{Explicit: link})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod go-w")
		chmod(t, realPath, 0o600)
	})
	t.Run("the real directory is checked", func(t *testing.T) {
		chmod(t, realDir, 0o777)
		defer chmod(t, realDir, 0o700)
		_, err := Load(Options{Explicit: link})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod o-w")
	})
	t.Run("the directory that holds the link is checked", func(t *testing.T) {
		chmod(t, linkDir, 0o777)
		defer chmod(t, linkDir, 0o700)
		_, err := Load(Options{Explicit: link})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod o-w "+linkDir)
	})
}

// TestLoad_projectFileChecks checks that the project file gets the checks of
// the global file: a cloned repository's file that others can change is
// refused like any other.
func TestLoad_projectFileChecks(t *testing.T) {
	t.Run("a file others can write to", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o620, 0o602, 0o666} {
			r := layout{global: minimalSite, project: projectSites}.load(t)
			require.NoError(t, r.err)
			chmod(t, r.projectPath, mode)

			_, err := r.again()
			require.Error(t, err, mode.String())
			assert.Contains(t, err.Error(), "chmod go-w "+r.projectPath)
		}
	})
	t.Run("a directory others can write to", func(t *testing.T) {
		r := layout{project: projectSites}.load(t)
		require.NoError(t, r.err)
		chmod(t, r.workDir, 0o777)
		defer chmod(t, r.workDir, 0o700)

		_, err := r.again()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod o-w "+r.workDir)
	})
	t.Run("a symlink is followed, and the real file is checked", func(t *testing.T) {
		realDir := realTempDir(t)
		realPath := filepath.Join(realDir, "acme.yaml")
		require.NoError(t, os.WriteFile(realPath, []byte(projectSites+"    notes: n.md\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(realDir, "n.md"), []byte("next to the real file"), 0o600))
		work := realTempDir(t)
		require.NoError(t, os.Symlink(realPath, filepath.Join(work, ".wp-agent.yaml")))

		opts := Options{WorkDir: work, Env: noGlobal(t)}
		cfg, err := Load(opts)
		require.NoError(t, err)
		got, err := cfg.Sites["acme"].ReadNotes()
		require.NoError(t, err)
		assert.Equal(t, "next to the real file", got)

		chmod(t, realPath, 0o666)
		_, err = Load(opts)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chmod go-w "+realPath)
	})
	t.Run("a symlink to nothing", func(t *testing.T) {
		work := realTempDir(t)
		require.NoError(t, os.Symlink(filepath.Join(work, "gone.yaml"), filepath.Join(work, ".wp-agent.yaml")))

		_, err := Load(Options{WorkDir: work, Env: noGlobal(t)})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "the project file "+filepath.Join(work, ".wp-agent.yaml")+" is a symlink to a file that doesn't exist")
	})
	t.Run("a named pipe", func(t *testing.T) {
		work := realTempDir(t)
		mkfifo(t, filepath.Join(work, ".wp-agent.yaml"))
		env := noGlobal(t)
		within(t, func() {
			_, err := Load(Options{WorkDir: work, Env: env})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "not a regular file")
		})
	})
}
