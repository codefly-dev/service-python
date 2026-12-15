package startedartifact

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/codefly-dev/service-python/pkg/uvproject"
)

// uvTree materializes a project tree without running uv: these cases are about
// which files the closure names, not about resolving an environment.
func uvTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	}
	return dir
}

// relativeTo renames the closure against the project so a case reads as the
// tree it describes.
func relativeTo(t *testing.T, root string, sources []string) []string {
	t.Helper()
	// Resolved, because the closure names canonical paths and a macOS temp dir
	// is reached as /var and resolves to /private/var — the same tree.
	resolved, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	root = resolved
	named := make([]string, 0, len(sources))
	for _, source := range sources {
		relative, err := filepath.Rel(root, source)
		require.NoError(t, err)
		named = append(named, filepath.ToSlash(relative))
	}
	slices.Sort(named)
	return named
}

// TestTheClosureIsTheCodeTheLockAndTheManifest pins what the digest is taken
// over: the project definition, the lock, and every file the running process
// can load — including the ones that are not `*.py`, since a changed prompt or
// schema is a changed service. Caches, the virtual environment and the tests
// are left out, each for a reason stated in startedartifact.go.
func TestTheClosureIsTheCodeTheLockAndTheManifest(t *testing.T) {
	service := t.TempDir()
	project := filepath.Join(service, "code")
	require.NoError(t, os.MkdirAll(project, 0o755))
	tree := uvTree(t, map[string]string{
		"code/pyproject.toml":           "[project]\nname = \"svc\"\n",
		"code/uv.lock":                  "version = 1\n",
		"code/src/main.py":              "app = None\n",
		"code/src/admin/router.py":      "\n",
		"code/src/prompts/system.txt":   "you are a service\n",
		"code/src/schema/response.json": "{}\n",
		// Every excluded fixture on these lines sits INSIDE the walked tree,
		// so the assertion depends on the exclusion rather than on the walk's
		// scope: dropping an entry from ephemeralSourceDirectories fails here.
		"code/src/__pycache__/main.cpython.pyc":  "cache\n",
		"code/src/admin/__pycache__/router.pyc":  "cache at depth\n",
		"code/src/.ruff_cache/0/entry":           "cache\n",
		"code/src/.pytest_cache/v/cache/nodeids": "[]\n",
		"code/src/.venv/bin/python":              "a venv inside the tree is still a venv\n",
		// These are outside it, which is what the walk's scope leaves out.
		"code/.venv/bin/python":         "not the interpreter here\n",
		"code/tests/test_admin.py":      "\n",
		"code/openapi/api.swagger.json": "{}\n",
	})

	sources, err := Sources(tree, filepath.Join(tree, "code"))
	require.NoError(t, err)
	require.Equal(t, []string{
		"code/pyproject.toml",
		"code/src/admin/router.py",
		"code/src/main.py",
		"code/src/prompts/system.txt",
		"code/src/schema/response.json",
		"code/uv.lock",
	}, relativeTo(t, tree, sources))
}

// TestTheClosureNamesTheWorkspaceLockWhereUVResolvesIt: a project that is a
// member of a uv workspace has no lock of its own — uv resolves the root's, and
// so does the image recipe. The artifact names the file that actually pins the
// build, not a path under the project that does not exist.
func TestTheClosureNamesTheWorkspaceLockWhereUVResolvesIt(t *testing.T) {
	tree := uvTree(t, map[string]string{
		"pyproject.toml":      "[tool.uv.workspace]\nmembers = [\"code\"]\n",
		"uv.lock":             "version = 1\n",
		"code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"code/src/main.py":    "app = None\n",
	})

	sources, err := Sources(tree, filepath.Join(tree, "code"))
	require.NoError(t, err)
	require.Equal(t, []string{
		"code/pyproject.toml",
		"code/src/main.py",
		"pyproject.toml",
		"uv.lock",
	}, relativeTo(t, tree, sources))
}

// TestTheClosureNamesAWorkspaceLockAboveTheService: uv climbs out of the
// service to find the workspace that lists the project, and resolves THAT
// root's lock. The image recipe refuses such a layout, because it would have to
// copy files the service does not own — but the runtime runs where the tree
// already is, and a service that starts and serves must not have its delivery
// refused for a layout uv handles. Reusing the recipe's helper here reported
// nothing at all, which the consumer surfaces as "the agent must implement
// runtime-started-artifact/v1" for an agent that does.
func TestTheClosureNamesAWorkspaceLockAboveTheService(t *testing.T) {
	tree := uvTree(t, map[string]string{
		// The repository root is the workspace root, and the service is below it.
		".git/HEAD":               "ref: refs/heads/main\n",
		"pyproject.toml":          "[tool.uv.workspace]\nmembers = [\"svc/code\"]\n",
		"uv.lock":                 "version = 1\n",
		"svc/code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"svc/code/src/main.py":    "app = None\n",
	})

	sources, err := Sources(filepath.Join(tree, "svc"), filepath.Join(tree, "svc", "code"))
	require.NoError(t, err, "a workspace root above the service is a layout uv resolves")
	require.Equal(t, []string{
		"pyproject.toml",
		"svc/code/pyproject.toml",
		"svc/code/src/main.py",
		"uv.lock",
	}, relativeTo(t, tree, sources))

	// The image recipe keeps its own refusal: it is the consumer that cannot
	// reach outside its build context.
	_, err = uvproject.EnclosingWorkspace(filepath.Join(tree, "svc"), filepath.Join(tree, "svc", "code"))
	require.ErrorContains(t, err, "the image build context cannot include it")
}

// TestAnUnreachableWorkspaceRootIsRefusedBeforeItsLock pins the order of the
// recipe's two refusals, which splitting the discovery out made swappable.
//
// A root the build context cannot reach is refused for THAT reason whether or
// not it has a lock: told to run `uv lock` there instead, a user would do the
// work and be refused anyway.
func TestAnUnreachableWorkspaceRootIsRefusedBeforeItsLock(t *testing.T) {
	tree := uvTree(t, map[string]string{
		".git/HEAD":               "ref: refs/heads/main\n",
		"pyproject.toml":          "[tool.uv.workspace]\nmembers = [\"svc/code\"]\n",
		"svc/code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"svc/code/src/main.py":    "app = None\n",
	})
	service, project := filepath.Join(tree, "svc"), filepath.Join(tree, "svc", "code")

	// No uv.lock anywhere, and the root is out of the service's reach.
	_, err := uvproject.EnclosingWorkspace(service, project)
	require.ErrorContains(t, err, "the image build context cannot include it")
	require.NotContains(t, err.Error(), "run `uv lock` there")

	// Reachable but unlocked is the other refusal, and still says so.
	locked := uvTree(t, map[string]string{
		".git/HEAD":               "ref: refs/heads/main\n",
		"svc/pyproject.toml":      "[tool.uv.workspace]\nmembers = [\"code\"]\n",
		"svc/code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"svc/code/src/main.py":    "app = None\n",
	})
	_, err = uvproject.EnclosingWorkspace(filepath.Join(locked, "svc"), filepath.Join(locked, "svc", "code"))
	require.ErrorContains(t, err, "run `uv lock` there")

	// And the runtime, which has no reachability rule, names the lock it
	// expected rather than inheriting either refusal.
	_, err = Sources(service, project)
	require.ErrorContains(t, err, "uv.lock")
	require.NotContains(t, err.Error(), "the image build context cannot include it")
}

// TestTheClosureRefusesToDescribeABuildItCannotRead: a missing lock is not an
// artifact with a gap in it. Naming the rest would have the consumer approve a
// digest that says nothing about the dependencies the process imported, so the
// agent reports no artifact and the consumer refuses by naming it.
func TestTheClosureRefusesToDescribeABuildItCannotRead(t *testing.T) {
	tree := uvTree(t, map[string]string{
		"code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"code/src/main.py":    "app = None\n",
	})
	_, err := Sources(tree, filepath.Join(tree, "code"))
	require.ErrorContains(t, err, "uv.lock")

	// And with no code to serve, there is likewise nothing to describe.
	bare := uvTree(t, map[string]string{
		"code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"code/uv.lock":        "version = 1\n",
	})
	_, err = Sources(bare, filepath.Join(bare, "code"))
	require.Error(t, err)
}

// TestTheClosureNamesEveryFileAbsolutely: the consumer resolves no relative
// path, so a project reached by a relative location is still named absolutely.
func TestTheClosureNamesEveryFileAbsolutely(t *testing.T) {
	tree := uvTree(t, map[string]string{
		"code/pyproject.toml": "[project]\nname = \"svc\"\n",
		"code/uv.lock":        "version = 1\n",
		"code/src/main.py":    "app = None\n",
	})
	working, err := os.Getwd()
	require.NoError(t, err)
	relative, err := filepath.Rel(working, tree)
	require.NoError(t, err)

	sources, err := Sources(relative, filepath.Join(relative, "code"))
	require.NoError(t, err)
	for _, source := range sources {
		require.True(t, filepath.IsAbs(source), "%s is not absolute", source)
	}
}

// ── the probe's answer ────────────────────────────────────

// TestTheInterpreterIsReadOutOfUVsOwnOutput: uv writes diagnostics of its own
// onto the stream the probe is read from, so the answer is found by its marker.
// Anything else — no marker, a relative path — is the agent not knowing what it
// ran, which is reported as no artifact rather than as a path.
func TestTheInterpreterIsReadOutOfUVsOwnOutput(t *testing.T) {
	interpreter, err := InterpreterFrom(
		"Using CPython 3.14.0\nResolved 12 packages in 3ms\n" + interpreterMarker + "/srv/code/.venv/bin/python\n")
	require.NoError(t, err)
	require.Equal(t, "/srv/code/.venv/bin/python", interpreter)

	_, err = InterpreterFrom("Using CPython 3.14.0\n")
	require.ErrorContains(t, err, "named no interpreter")

	_, err = InterpreterFrom(interpreterMarker + ".venv/bin/python\n")
	require.ErrorContains(t, err, "not an absolute path")

	_, err = InterpreterFrom(interpreterMarker + "\n")
	require.ErrorContains(t, err, "named no interpreter")
}

// The probe names the uv.lock it is about to report as part of the build, so it
// must neither sync the environment nor re-lock. The behaviour against a dirty
// project is asserted by the agents that launch it; this pins the flags that
// state it.
func TestTheInterpreterProbeNeitherSyncsNorLocks(t *testing.T) {
	require.Equal(t, "run", interpreterProbe[0])
	require.Contains(t, interpreterProbe, "--no-sync")
	require.Contains(t, interpreterProbe, "--frozen")
}
