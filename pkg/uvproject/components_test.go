package uvproject

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every top-level package beside src ships, and nothing that is not part of
// the application does: the tests, caches, virtual environments, hidden
// directories, and a directory with no __init__.py.
func TestImageComponentsShipEveryApplicationPackage(t *testing.T) {
	source := filepath.Join(t.TempDir(), "code")
	for _, file := range []string{
		"src/__init__.py", "shared/__init__.py", "agents/__init__.py",
		"tests/__init__.py", ".venv/__init__.py", "__pycache__/__init__.py", ".hidden/__init__.py",
		"scripts/run.py",
	} {
		writeFile(t, filepath.Join(source, file), "")
	}
	components, err := ImageComponents(source, []string{"code/src"})
	require.NoError(t, err)
	require.Equal(t, []string{"code/src", "code/agents", "code/shared"}, components)
}

func TestImageComponentsNeedAProject(t *testing.T) {
	_, err := ImageComponents(filepath.Join(t.TempDir(), "missing"), nil)
	require.ErrorContains(t, err, "cannot list the Python project")
}

func TestDockerignoreIsNamedOnlyWhenRendered(t *testing.T) {
	require.Equal(t, "dockerignore", DockerignoreOf([]string{"Dockerfile", "dockerignore"}))
	require.Empty(t, DockerignoreOf([]string{"Dockerfile"}))
}

func TestSyncWithoutAStageDirectoryIsRefusedForLockedGitSources(t *testing.T) {
	source := filepath.Join(t.TempDir(), "code")
	writeFile(t, filepath.Join(source, "uv.lock"), lockWith("https://h.example/acme/kept"))
	require.NoError(t, os.MkdirAll(source, 0o755))
	err := Sync(t.Context(), nil, SyncOptions{ServiceDir: filepath.Dir(source), SourceDir: source, Container: true})
	require.ErrorContains(t, err, "needs a stage directory")
}
