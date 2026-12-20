package uvproject

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/codefly-dev/core/agents/services"
	builderv1 "github.com/codefly-dev/core/generated/go/codefly/services/builder/v1"
	"github.com/stretchr/testify/require"
)

const (
	commitA = "8b58bb4786656900153af99dd758fc496b9c3c96"
	commitB = "90db9b742baa9c07532cc08a90d58e790b881312"
)

// writeFile writes content at path, creating parents.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// workspaceRequiresPython is outside the Python the base image carries, so the
// image build has to use the interpreter uv installs for the project, as the
// host does.
const workspaceRequiresPython = ">=3.11,<3.12"

// uvWorkspaceService lays a service out the way a uv workspace member project
// is: the service directory is the workspace root and holds the one uv.lock,
// `code/` is a member depending on a library member `{ workspace = true }` —
// which uv honours only under an ancestor root — and `code/` has no lock of
// its own.
func uvWorkspaceService(t *testing.T, serviceDir, requiresPython string) {
	t.Helper()
	_ = os.Remove(filepath.Join(serviceDir, "code", "uv.lock"))
	writeFile(t, filepath.Join(serviceDir, "pyproject.toml"), `[tool.uv.workspace]
members = ["code", "packages/*"]
exclude = ["packages/scratch"]
`)
	writeFile(t, filepath.Join(serviceDir, "packages", "greeting", "pyproject.toml"), fmt.Sprintf(`[project]
name = "greeting"
version = "0.1.0"
requires-python = %q
dependencies = []

[build-system]
requires = ["uv_build>=0.8,<0.13"]
build-backend = "uv_build"
`, requiresPython))
	writeFile(t, filepath.Join(serviceDir, "packages", "greeting", "src", "greeting", "__init__.py"), "TEXT = \"hello from a workspace member\"\n")
	writeFile(t, filepath.Join(serviceDir, "code", "pyproject.toml"), fmt.Sprintf(`[project]
name = "example-service"
version = "0.1.0"
requires-python = %q
dependencies = ["greeting"]

[tool.uv]
package = false

[tool.uv.sources]
greeting = { workspace = true }
`, requiresPython))
}

// gitSourcesLock is a lock in the form uv writes it: two packages built from
// subdirectories of one repository at one commit, the same repository at a
// second commit, an ssh source with a port, sources a recipe cannot declare
// (http, file, a credential, percent-encoding, "@" in the path), and a
// registry package.
var gitSourcesLock = fmt.Sprintf(`version = 1
requires-python = ">=3.12"

[[package]]
name = "liba"
version = "0.1.0"
source = { git = "https://git.example.invalid/acme/mono?subdirectory=liba&rev=%[1]s#%[1]s" }

[[package]]
name = "libb"
version = "0.1.0"
source = { git = "https://git.example.invalid/acme/mono?subdirectory=libb&rev=%[1]s#%[1]s" }

[[package]]
name = "libc"
version = "0.2.0"
source = { git = "https://git.example.invalid/acme/mono?subdirectory=libc&rev=%[2]s#%[2]s" }

[[package]]
name = "libd"
version = "0.1.0"
source = { git = "ssh://git@git.example.invalid:2222/acme/tools.git?rev=main#%[2]s" }

[[package]]
name = "libe"
version = "0.1.0"
source = { git = "http://token@git.example.invalid/acme/plain?rev=main#%[1]s" }

[[package]]
name = "libf"
version = "0.1.0"
source = { git = "file:///srv/local?rev=main#%[1]s" }

[[package]]
name = "libg"
version = "0.1.0"
source = { git = "https://TOKEN@git.example.invalid/acme/secret?rev=main#%[1]s" }

[[package]]
name = "libh"
version = "0.1.0"
source = { git = "https://git.example.invalid/Team%%20Project/repo?rev=main#%[1]s" }

[[package]]
name = "libi"
version = "0.1.0"
source = { git = "https://git.example.invalid/acme/lib@v1?rev=main#%[1]s" }

[[package]]
name = "six"
version = "1.17.0"
source = { registry = "https://pypi.org/simple" }
`, commitA, commitB)

var gitSourcesDeclared = []*builderv1.GitSourceDownload{
	{Repository: "https://git.example.invalid/acme/mono", Commit: commitA, MirrorContext: "uvsources"},
	{Repository: "https://git.example.invalid/acme/mono", Commit: commitB, MirrorContext: "uvsources"},
	{Repository: "ssh://git@git.example.invalid:2222/acme/tools.git", Commit: commitB, MirrorContext: "uvsources"},
}

func requireDeclares(t *testing.T, want, got []*builderv1.GitSourceDownload) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		require.Equal(t, want[i].String(), got[i].String())
	}
}

// lockWith is a uv-form lock with one package per git source, all at commitA.
func lockWith(sources ...string) string {
	lock := "version = 1\n"
	for i, source := range sources {
		lock += fmt.Sprintf("\n[[package]]\nname = \"lib%d\"\nversion = \"0.1.0\"\nsource = { git = \"%s?rev=main#%s\" }\n", i, source, commitA)
	}
	return lock
}

func TestEnclosingWorkspaceFindsTheMembership(t *testing.T) {
	service := t.TempDir()
	writeFile(t, filepath.Join(service, "module.codefly.yaml"), "name: mod\n")
	uvWorkspaceService(t, service, workspaceRequiresPython)
	writeFile(t, filepath.Join(service, "uv.lock"), "version = 1\n")

	membership, err := EnclosingWorkspace(service, filepath.Join(service, "code"))
	require.NoError(t, err)
	require.Equal(t, &WorkspaceMembership{Root: ".", Member: "code"}, membership)
}

func TestEnclosingWorkspaceLeavesAProjectWithItsOwnLock(t *testing.T) {
	service := t.TempDir()
	uvWorkspaceService(t, service, workspaceRequiresPython)
	writeFile(t, filepath.Join(service, "uv.lock"), "version = 1\n")
	writeFile(t, filepath.Join(service, "code", "uv.lock"), "version = 1\n")

	membership, err := EnclosingWorkspace(service, filepath.Join(service, "code"))
	require.NoError(t, err)
	require.Nil(t, membership, "a project with its own lock is its own root")
}

func TestEnclosingWorkspaceHonoursMembersAndExclude(t *testing.T) {
	workspace := &uvWorkspaceTable{Members: []string{"code", "packages/*"}, Exclude: []string{"packages/scratch"}}
	require.True(t, workspace.lists("code"))
	require.True(t, workspace.lists("packages/greeting"))
	require.False(t, workspace.lists("packages/scratch"), "an excluded directory is not a member")
	require.False(t, workspace.lists("tools"), "an unlisted directory is not a member")

	service := t.TempDir()
	writeFile(t, filepath.Join(service, "pyproject.toml"), "[tool.uv.workspace]\nmembers = [\"packages/*\"]\n")
	writeFile(t, filepath.Join(service, "uv.lock"), "version = 1\n")
	writeFile(t, filepath.Join(service, "code", "pyproject.toml"), "[project]\nname = \"x\"\nversion = \"0\"\n")
	membership, err := EnclosingWorkspace(service, filepath.Join(service, "code"))
	require.NoError(t, err)
	require.Nil(t, membership, "uv treats an unlisted project as standalone")
}

func TestEnclosingWorkspaceRefusesAWorkspaceWithoutALock(t *testing.T) {
	service := t.TempDir()
	uvWorkspaceService(t, service, workspaceRequiresPython)
	_, err := EnclosingWorkspace(service, filepath.Join(service, "code"))
	require.ErrorContains(t, err, "has no uv.lock")
}

func TestEnclosingWorkspaceRefusesARootOutsideTheService(t *testing.T) {
	repository := t.TempDir()
	writeFile(t, filepath.Join(repository, "module.codefly.yaml"), "name: mod\n")
	writeFile(t, filepath.Join(repository, "pyproject.toml"), "[tool.uv.workspace]\nmembers = [\"services/*/code\"]\n")
	writeFile(t, filepath.Join(repository, "uv.lock"), "version = 1\n")
	service := filepath.Join(repository, "services", "api")
	writeFile(t, filepath.Join(service, "code", "pyproject.toml"), "[project]\nname = \"api\"\nversion = \"0\"\n")

	_, err := EnclosingWorkspace(service, filepath.Join(service, "code"))
	require.ErrorContains(t, err, "outside the service")
}

// TestLockedGitSourcesDeclaresEachLockedCommitOnce reads the URL uv hands git
// (the recorded one up to its query) and the locked commit, sorted, with a
// repository at one commit declared once however many packages it builds. The
// http and file sources are left out, named by package for the warning, and
// left to the build to fetch as before.
func TestLockedGitSourcesDeclaresEachLockedCommitOnce(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "uv.lock")
	writeFile(t, lock, gitSourcesLock)
	declared, unmirrored, err := LockedGitSources(lock)
	require.NoError(t, err)
	requireDeclares(t, gitSourcesDeclared, declared)
	require.Equal(t, []UnmirroredSource{
		{Package: "libe", Reason: "repository must start with https:// or ssh://"},
		{Package: "libf", Reason: "repository must start with https:// or ssh://"},
		{Package: "libg", Reason: "repository must carry no user information over https"},
		{Package: "libh", Reason: "repository must carry no percent-encoding"},
		{Package: "libi", Reason: "repository must carry no @ in the path"},
	}, unmirrored)

	mirrors := GitMirrors(declared)
	require.Len(t, mirrors, 2, "one mirror per repository")
	require.Equal(t, services.GitSourceMirrorPath("https://git.example.invalid/acme/mono"), mirrors[0].Path)
}

// TestLockedGitSourcesRefusesAnUnpinnedSource: uv always records the full
// commit id, so a git source without one is a malformed lock. The error names
// the package, never the URL, which may carry a credential.
func TestLockedGitSourcesRefusesAnUnpinnedSource(t *testing.T) {
	for _, source := range []string{"https://token@git.example.invalid/acme/mono?rev=main", "https://token@git.example.invalid/acme/mono#8b58bb4"} {
		lock := filepath.Join(t.TempDir(), "uv.lock")
		writeFile(t, lock, fmt.Sprintf("version = 1\n\n[[package]]\nname = \"liba\"\nversion = \"0.1.0\"\nsource = { git = %q }\n", source))
		_, _, err := LockedGitSources(lock)
		require.ErrorContains(t, err, `package "liba"`)
		require.NotContains(t, err.Error(), "token")
	}
}

// TestLockedGitSourcesLeavesOutAPrefixOfAnUndeclaredSource: git's insteadOf
// rewrites every URL that begins with the declared one, so a declared URL
// that begins another locked source's undeclared URL would send that source to
// the wrong mirror. It is left out too, until no such capture remains.
func TestLockedGitSourcesLeavesOutAPrefixOfAnUndeclaredSource(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "uv.lock")
	writeFile(t, lock, lockWith("https://h.example/acme/mono", "https://h.example/acme/mono@v1",
		"https://h.example/acme/x", "https://h.example/acme/xy", "https://h.example/acme/xyz@v1", "https://h.example/acme/kept"))
	declared, unmirrored, err := LockedGitSources(lock)
	require.NoError(t, err)
	requireDeclares(t, []*builderv1.GitSourceDownload{{Repository: "https://h.example/acme/kept", Commit: commitA, MirrorContext: "uvsources"}}, declared)
	var names []string
	for _, source := range unmirrored {
		names = append(names, source.Package)
	}
	require.ElementsMatch(t, []string{"lib0", "lib1", "lib2", "lib3", "lib4"}, names)
	require.Contains(t, unmirrored, UnmirroredSource{Package: "lib0", Reason: prefixCaptureReason})
	require.Contains(t, unmirrored, UnmirroredSource{Package: "lib2", Reason: prefixCaptureReason})
}

// TestLockedGitSourcesKeepsALongerDeclaredSource: git applies the longest
// matching insteadOf, so two declared URLs, one beginning the other, each
// reach their own mirror.
func TestLockedGitSourcesKeepsALongerDeclaredSource(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "uv.lock")
	writeFile(t, lock, lockWith("https://h.example/acme/mono", "https://h.example/acme/mono.git"))
	declared, unmirrored, err := LockedGitSources(lock)
	require.NoError(t, err)
	require.Empty(t, unmirrored)
	require.Len(t, declared, 2)
}

func TestAssembleContextExcludesPriorServiceRecipes(t *testing.T) {
	root := t.TempDir()
	service := filepath.Join(root, "services", "backend")
	source := filepath.Join(service, "code")
	output := t.TempDir()
	writeFile(t, filepath.Join(root, "module.codefly.yaml"), "name: preview")
	writeFile(t, filepath.Join(root, "packages", "runtime", "lib.py"), "")
	writeFile(t, filepath.Join(source, "pyproject.toml"), "[tool.uv.sources]\nruntime = { path = '../../../packages/runtime' }\n")
	writeFile(t, filepath.Join(service, "build-recipes", "old", "marker"), "old")
	writeFile(t, filepath.Join(source, "build-recipes", "input"), "keep")
	ctx, err := AssembleContext(service, source, output)
	require.NoError(t, err)
	require.NotNil(t, ctx)
	staged := filepath.Join(output, ctx.ServicePrefix)
	require.FileExists(t, filepath.Join(staged, "code", "build-recipes", "input"))
	require.NoDirExists(t, filepath.Join(staged, "build-recipes"))
}
