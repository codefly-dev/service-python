package runtime_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	runtimev1 "github.com/codefly-dev/core/generated/go/codefly/services/runtime/v1"
	"github.com/codefly-dev/core/resources"

	pythonruntime "github.com/codefly-dev/service-python/pkg/runtime"
	pythonservice "github.com/codefly-dev/service-python/pkg/service"
)

func lintService(t *testing.T, files map[string]string) *runtimev1.LintResponse {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	svc.SourceLocation = root
	resp, err := pythonruntime.New(svc).Lint(context.Background(), &runtimev1.LintRequest{})
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	return resp
}

// TestLintRefusesRequirementFiles is the codefly-uv-only rule: any pip
// requirements file in a Python service fails lint, one finding per file,
// with the uv commands that replace it, even when ruff itself is clean.
func TestLintRefusesRequirementFiles(t *testing.T) {
	resp := lintService(t, map[string]string{
		"pyproject.toml":         "[project]\nname = \"app\"\nversion = \"0.1.0\"\n",
		"app.py":                 "print(\"ok\")\n",
		"requirements.txt":       "flask\n",
		"requirements/tests.txt": "pytest\n",
	})
	if resp.GetStatus().GetState() != runtimev1.LintStatus_ERROR {
		t.Fatalf("lint state = %s, want ERROR:\n%s", resp.GetStatus().GetState(), resp.GetOutput())
	}
	for _, want := range []string{
		"requirements.txt: " + pythonruntime.UvOnlyLintRule,
		"requirements/tests.txt: " + pythonruntime.UvOnlyLintRule,
		"uv add -r",
	} {
		if !strings.Contains(resp.GetOutput(), want) {
			t.Fatalf("lint output missing %q:\n%s", want, resp.GetOutput())
		}
	}
}

func TestLintPassesAUvProject(t *testing.T) {
	resp := lintService(t, map[string]string{
		"pyproject.toml": "[project]\nname = \"app\"\nversion = \"0.1.0\"\n",
		"app.py":         "print(\"ok\")\n",
	})
	if resp.GetStatus().GetState() != runtimev1.LintStatus_SUCCESS || strings.Contains(resp.GetOutput(), pythonruntime.UvOnlyLintRule) {
		t.Fatalf("lint = %s, want SUCCESS without uv-only findings:\n%s", resp.GetStatus().GetState(), resp.GetOutput())
	}
}
