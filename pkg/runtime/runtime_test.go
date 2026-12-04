package runtime_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	runtimev1 "github.com/codefly-dev/core/generated/go/codefly/services/runtime/v1"
	"github.com/codefly-dev/core/resources"
	selectioncontract "github.com/codefly-dev/core/runners/testselection"

	pythonruntime "github.com/codefly-dev/service-python/pkg/runtime"
	pythonservice "github.com/codefly-dev/service-python/pkg/service"
)

// TestRuntimeEmbedsService verifies the embedding chain:
//
//	runtime.Runtime → *service.Service → *services.Base
//
// Specializations rely on this chain to inherit Wool, Logger, Location,
// Identity, etc. via method promotion. If embedding is replaced with a
// named field this test breaks loudly.
func TestRuntimeEmbedsService(t *testing.T) {
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	rt := pythonruntime.New(svc)

	if rt == nil {
		t.Fatal("New returned nil")
	}
	if rt.Service != svc {
		t.Error("embedded Service is not the same pointer passed to New")
	}
	// Promoted fields from *services.Base must be reachable on *Runtime.
	// If these compile, the chain is intact; no runtime assertion needed.
	_ = rt.Base     // from services.Base promoted through *pythonservice.Service
	_ = rt.Settings // from pythonservice.Service
	_ = rt.Runtime  // from services.RuntimeServer
}

func TestRuntimeInitDoesNotMutateSourceCheckout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\nname = \"read-only-init\"\nversion = \"0.1.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = dir
	rt := pythonruntime.New(svc)
	if _, err := rt.Init(context.Background(), &runtimev1.InitRequest{}); err != nil {
		t.Fatalf("Init: %v", err)
	}

	for _, generated := range []string{"uv.lock", ".venv"} {
		if _, err := os.Stat(filepath.Join(dir, generated)); !os.IsNotExist(err) {
			t.Fatalf("Init generated %s in source checkout", generated)
		}
	}
}

// TestRuntimeHonorsTypedSelectionWithDefaultRunner locks the remote Python
// agent to the same contract as Codefly's local library: a markerless Python
// workspace uses the real default runner, runs only the selected case, and
// returns the structured acknowledgement even though the selected test fails.
func TestRuntimeHonorsTypedSelectionWithDefaultRunner(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	dir := t.TempDir()
	content := "import unittest\n\n\nclass CalculatorTests(unittest.TestCase):\n    def test_selected_failure(self):\n        self.assertEqual(1, 2)\n\n    def test_unselected_pass(self):\n        self.assertEqual(2, 2)\n"
	if err := os.WriteFile(filepath.Join(dir, "test_calc.py"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = dir
	rt := pythonruntime.New(svc)
	req := &runtimev1.TestRequest{
		Selection: &runtimev1.TestSelection{Scope: &runtimev1.TestSelection_TestCase{TestCase: &runtimev1.TestCaseSelection{
			Path:          "test_calc.py",
			QualifiedName: []string{"CalculatorTests", "test_selected_failure"},
		}}},
		SelectionId: "markerless-python-selected-case",
	}
	resp, err := rt.Test(context.Background(), req)
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if err := selectioncontract.VerifyAcknowledgement(req, resp); err != nil {
		t.Fatalf("selection acknowledgement: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_FAILED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetFailed() != 1 {
		t.Fatalf("selected result = %s counts=%+v, want only one failing case", resp.GetResult().GetState(), resp.GetCounts())
	}
	assertRuntimeTestLeftSourceClean(t, dir)
}

// TestRuntimeTypedSelectionReplacesBroadPytestDiscovery proves that the exact
// semantic selector is the whole collection scope. The project formula is
// intentionally broad and contains an unrelated collection crash; retaining
// that operand would produce a false red result even though the selected case
// passes. Real uv + pytest exercise the production boundary without mocks.
func TestRuntimeTypedSelectionReplacesBroadPytestDiscovery(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broadpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest --pyargs broadpkg {posargs}
`,
		"broadpkg/__init__.py":    "",
		"broadpkg/test_broken.py": "raise RuntimeError('unselected collection must not run')\n",
		"test_selected.py":        "def test_selected_pass():\n    assert 2 + 2 == 4\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	rt := pythonruntime.New(svc)
	req := &runtimev1.TestRequest{
		Selection: &runtimev1.TestSelection{Scope: &runtimev1.TestSelection_TestCase{TestCase: &runtimev1.TestCaseSelection{
			Path:          "test_selected.py",
			QualifiedName: []string{"test_selected_pass"},
		}}},
		SelectionId: "formula-exact-python-selected-case",
	}
	resp, err := rt.Test(context.Background(), req)
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if err := selectioncontract.VerifyAcknowledgement(req, resp); err != nil {
		t.Fatalf("selection acknowledgement: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("selected result = %s counts=%+v, want only one passing case\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaTargetReplacesBroadPytestDiscovery proves the public
// target field is execution scope even when the project-derived formula names
// broad pytest roots. The runtime owns the argv translation; callers provide
// only target data. An unrelated collection crash makes accidental widening
// observable through real uv + pytest.
func TestRuntimeFormulaTargetReplacesBroadPytestDiscovery(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broadpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest --pyargs broadpkg {posargs}
`,
		"broadpkg/__init__.py":    "",
		"broadpkg/test_broken.py": "raise RuntimeError('unselected collection must not run')\n",
		"test_selected.py":        "def test_selected_pass():\n    assert 2 + 2 == 4\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Test(context.Background(), &runtimev1.TestRequest{
		Target: "test_selected.py::test_selected_pass",
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("targeted result = %s counts=%+v, want only one passing case\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaCombinesFileTargetAndRelativeNodeFilter is the exact
// production request shape emitted by Mind's regression-test capability. A
// relative `Class::method` filter belongs beneath the file target; passing the
// two strings as independent pytest operands collects zero tests.
func TestRuntimeFormulaCombinesFileTargetAndRelativeNodeFilter(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest {posargs}
`,
		"test_selected.py": `class TestThing:
    def test_selected_pass(self):
        assert 2 + 2 == 4

    def test_unselected_fail(self):
        assert False
`,
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Test(context.Background(), &runtimev1.TestRequest{
		Target: "test_selected.py", Filters: []string{"TestThing::test_selected_pass"},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("relative-node result = %s counts=%+v, want one selected passing case\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaExactFilterReplacesBroadPytestDiscovery proves exact node
// identities carried in the repeated filters field remain exact targets. This
// is the shape used by result-driven graders that own a set of test identities.
func TestRuntimeFormulaExactFilterReplacesBroadPytestDiscovery(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broadpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest --pyargs broadpkg {posargs}
`,
		"broadpkg/__init__.py":    "",
		"broadpkg/test_broken.py": "raise RuntimeError('unselected collection must not run')\n",
		"test_selected.py":        "def test_selected_pass():\n    assert 2 + 2 == 4\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Test(context.Background(), &runtimev1.TestRequest{
		Filters: []string{"test_selected.py::test_selected_pass"},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("filtered result = %s counts=%+v, want only one passing case\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaNameFilterUsesPytestExpression proves ordinary name
// filters retain the project-derived discovery roots and become runner-owned
// pytest expressions rather than invalid positional paths.
func TestRuntimeFormulaNameFilterUsesPytestExpression(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broadpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest --pyargs broadpkg {posargs}
`,
		"broadpkg/__init__.py": "",
		"broadpkg/test_cases.py": `def test_selected_pass():
    assert 2 + 2 == 4

def test_unselected_fail():
    assert False
`,
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Test(context.Background(), &runtimev1.TestRequest{
		Filters: []string{"test_selected_pass"},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("name-filtered result = %s counts=%+v, want one selected passing case\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaRegexAlternationUsesPytestExpression proves the public
// regex filter contract remains runner-neutral. The Python plugin expands a
// finite regex alternation into pytest's Boolean name grammar; callers never
// need to know that pytest rejects the regex `|` operator in `-k`.
func TestRuntimeFormulaRegexAlternationUsesPytestExpression(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "broadpkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"tox.ini": `[testenv]
commands = pytest --pyargs broadpkg {posargs}
`,
		"broadpkg/__init__.py": "",
		"broadpkg/test_cases.py": `def test_selected_one():
    assert True

def test_selected_two():
    assert True

def test_unselected_failure():
    assert False
`,
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Test(context.Background(), &runtimev1.TestRequest{
		Filters: []string{`test_selected_one|test_selected_two`},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 2 || resp.GetCounts().GetPassed() != 2 {
		t.Fatalf("regex-filtered result = %s counts=%+v, want two selected passing cases\n%s", resp.GetResult().GetState(), resp.GetCounts(), resp.GetOutput())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeFormulaNormalizesUnittestDisplaySelection proves the production
// agent boundary accepts the canonical case identity returned by unittest
// (`method (module.Class)`) and routes it back through a formula that consumes
// dotted loader names. Result-driven callers must not need Python runner
// grammar, and an unselected failure makes accidental suite widening visible.
func TestRuntimeFormulaNormalizesUnittestDisplaySelection(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	testsDir := filepath.Join(root, "tests")
	if err := os.MkdirAll(testsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := `import sys
import unittest

names = [arg for arg in sys.argv[1:] if not arg.startswith("--")]
suite = unittest.defaultTestLoader.loadTestsFromNames(names or ["test_sample"])
result = unittest.TextTestRunner().run(suite)
raise SystemExit(0 if result.wasSuccessful() else 1)
`
	cases := `import unittest

class SampleTests(unittest.TestCase):
    def test_selected_pass(self):
        self.assertEqual(2, 2)

    def test_unselected_failure(self):
        self.assertEqual(1, 2)
`
	for path, content := range map[string]string{
		filepath.Join(testsDir, "runtests.py"):    runner,
		filepath.Join(testsDir, "test_sample.py"): cases,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	rt := pythonruntime.New(svc)
	resp, err := rt.Test(context.Background(), &runtimev1.TestRequest{
		Filters: []string{"test_selected_pass (test_sample.SampleTests)"},
		Formula: &runtimev1.TestFormula{
			Command:      []string{"python", "runtests.py"},
			Output:       "unittest-text",
			Provisioning: map[string]string{"cwd": "tests"},
		},
	})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("selected result = %s counts=%+v message=%q, want only the selected passing case", resp.GetResult().GetState(), resp.GetCounts(), resp.GetResult().GetMessage())
	}
	if len(resp.GetSuites()) != 1 || len(resp.GetSuites()[0].GetCases()) != 1 ||
		resp.GetSuites()[0].GetCases()[0].GetFullName() != "test_sample.SampleTests.test_selected_pass" {
		t.Fatalf("typed selected cases = %+v, want the exact unittest case identity", resp.GetSuites())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// TestRuntimeDefaultRunnerMaterializesDeclaredDependencies proves the remote
// agent surface, not only Core's helper. The imported package is available
// exclusively through the project's pyproject.toml, so a pytest-only uv
// overlay must fail and the project-derived provisioning contract must pass.
func TestRuntimeDefaultRunnerMaterializesDeclaredDependencies(t *testing.T) {
	if _, err := exec.LookPath("uv"); err != nil {
		t.Fatalf("uv is required for the production Python runtime: %v", err)
	}
	root := t.TempDir()
	// A separate local distribution outside the checkout, referenced by URL
	// the way a uv project declares one.
	dependencyDir := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		target := filepath.Join(root, path)
		if rel, ok := strings.CutPrefix(path, "supportdep/"); ok {
			target = filepath.Join(dependencyDir, rel)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("supportdep/pyproject.toml", `[build-system]
requires = ["setuptools>=68"]
build-backend = "setuptools.build_meta"

[project]
name = "codefly-agent-declared-probe-dependency"
version = "0.0.1"

[tool.setuptools]
py-modules = ["agent_declared_probe_dependency"]
`)
	write("supportdep/agent_declared_probe_dependency.py", "VALUE = 'from-agent-declared-dependencies'\n")
	write("pyproject.toml", `[build-system]
requires = ["setuptools>=68"]
build-backend = "setuptools.build_meta"

[project]
name = "codefly-agent-declared-probe-project"
version = "0.0.1"
dependencies = ["codefly-agent-declared-probe-dependency @ file://`+filepath.ToSlash(dependencyDir)+`"]

[tool.setuptools]
py-modules = []
`)
	write("test_declared_dependency.py", `import agent_declared_probe_dependency

def test_dependency_was_materialized_from_project_declaration():
    assert agent_declared_probe_dependency.VALUE == "from-agent-declared-dependencies"
`)

	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	rt := pythonruntime.New(svc)
	resp, err := rt.Test(context.Background(), &runtimev1.TestRequest{})
	if err != nil {
		t.Fatalf("Test: %v", err)
	}
	if resp.GetResult().GetState() != runtimev1.TestRunResult_PASSED || resp.GetCounts().GetTotal() != 1 || resp.GetCounts().GetPassed() != 1 {
		t.Fatalf("result = %s counts=%+v message=%q, want one passed test", resp.GetResult().GetState(), resp.GetCounts(), resp.GetResult().GetMessage())
	}
	assertRuntimeTestLeftSourceClean(t, root)
}

// assertRuntimeTestLeftSourceClean proves the production agent's default Test
// RPC is observational even when uv invokes a packaging backend for the root
// project or a local declared dependency.
func assertRuntimeTestLeftSourceClean(t *testing.T, root string) {
	t.Helper()
	for _, generated := range []string{"uv.lock", ".venv", ".pytest_cache", "__pycache__", ".cache"} {
		if _, err := os.Stat(filepath.Join(root, generated)); !os.IsNotExist(err) {
			t.Fatalf("production agent generated %s in source checkout", generated)
		}
	}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() && strings.HasSuffix(entry.Name(), ".egg-info") {
			t.Fatalf("production agent generated package metadata in source checkout: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("inspect source checkout after agent test: %v", err)
	}
}
