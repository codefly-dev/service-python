package builder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	builderv1 "github.com/codefly-dev/core/generated/go/codefly/services/builder/v1"
	"github.com/codefly-dev/core/languages/pythondeps"
	"github.com/codefly-dev/core/resources"

	pythonservice "github.com/codefly-dev/service-python/pkg/service"
)

func TestConfigureBatchIsAtomicAndUnsetRestoresDerivation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	configured := &resources.Service{
		Name:    "python-unit",
		Version: "0.0.0",
		Agent:   &resources.Agent{Kind: "codefly:service", Name: "python"},
		Test: &resources.TestFormula{
			Provisioning: map[string]string{"editable": "false", "with": "pytest"},
			Env:          map[string]string{"CFLAGS": "-Werror"},
		},
	}
	configured.WithDir(dir)
	if err := configured.Save(ctx); err != nil {
		t.Fatal(err)
	}

	svc := pythonservice.New(configured.Agent)
	svc.Base.Service = configured
	b := New(svc)

	reset, err := b.Configure(ctx, &builderv1.ConfigureRequest{Changes: []*builderv1.ConfigChange{
		{Path: "test.provisioning.editable", Op: builderv1.ConfigChange_UNSET},
		{Path: "test.provisioning.with", Value: "hypothesis", Op: builderv1.ConfigChange_APPEND},
		{Path: "test.env.CFLAGS", Op: builderv1.ConfigChange_UNSET},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if reset.GetState().GetState() != builderv1.ConfigureStatus_SUCCESS {
		t.Fatalf("reset configuration failed: %+v", reset.GetState())
	}
	if _, exists := configured.Test.Provisioning["editable"]; exists {
		t.Fatalf("editable override survived UNSET: %v", configured.Test.Provisioning)
	}
	if got := configured.Test.Provisioning["with"]; got != "pytest,hypothesis" {
		t.Fatalf("with = %q, want ordered idempotent append", got)
	}
	if len(configured.Test.Env) != 0 {
		t.Fatalf("environment override survived UNSET: %v", configured.Test.Env)
	}

	before, err := os.ReadFile(filepath.Join(dir, resources.ServiceConfigurationName))
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := b.Configure(ctx, &builderv1.ConfigureRequest{Changes: []*builderv1.ConfigChange{
		{Path: "test.provisioning.python", Value: "3.11", Op: builderv1.ConfigChange_SET},
		{Path: "test.env.CFLAGS", Value: "-O0", Op: builderv1.ConfigChange_APPEND},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if rejected.GetState().GetState() != builderv1.ConfigureStatus_ERROR {
		t.Fatalf("invalid batch was accepted: %+v", rejected.GetState())
	}
	if _, exists := configured.Test.Provisioning["python"]; exists {
		t.Fatalf("rejected batch partially mutated live configuration: %v", configured.Test.Provisioning)
	}
	after, err := os.ReadFile(filepath.Join(dir, resources.ServiceConfigurationName))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("rejected batch changed persisted configuration\nbefore:\n%s\nafter:\n%s", before, after)
	}

	cleared, err := b.Configure(ctx, &builderv1.ConfigureRequest{Changes: []*builderv1.ConfigChange{
		{Path: "test.provisioning.with", Op: builderv1.ConfigChange_UNSET},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.GetState().GetState() != builderv1.ConfigureStatus_SUCCESS {
		t.Fatalf("clear configuration failed: %+v", cleared.GetState())
	}
	if configured.Test != nil {
		t.Fatalf("empty explicit formula must be removed so project derivation owns the baseline: %+v", configured.Test)
	}
	persisted, err := os.ReadFile(filepath.Join(dir, resources.ServiceConfigurationName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(persisted), "test:") {
		t.Fatalf("empty test override persisted instead of exposing derivation:\n%s", persisted)
	}
}

func TestApplyConfigChangeRejectsUnknownOperation(t *testing.T) {
	tf := &resources.TestFormula{}
	err := applyConfigChange(t.TempDir(), tf, &builderv1.ConfigChange{
		Path:  "test.provisioning.python",
		Value: "3.11",
		Op:    builderv1.ConfigChange_UNKNOWN,
	})
	if err == nil || !strings.Contains(err.Error(), "UNKNOWN") {
		t.Fatalf("unknown operation error = %v", err)
	}
	if !testFormulaEmpty(tf) {
		t.Fatalf("rejected operation mutated formula: %+v", tf)
	}
}

func TestApplyConfigChangeEnforcesAdvertisedProvisioningSemantics(t *testing.T) {
	root := t.TempDir()

	valid := []struct {
		path  string
		value string
		op    builderv1.ConfigChange_Op
	}{
		{path: "test.provisioning.with", value: "pyerfa>=2.0.1.1", op: builderv1.ConfigChange_APPEND},
		{path: "test.provisioning.requirements", op: builderv1.ConfigChange_UNSET},
		{path: "test.provisioning.no_build_isolation", value: "true", op: builderv1.ConfigChange_SET},
		{path: "test.provisioning.exclude_newer", value: "2025-01-01T00:00:00Z", op: builderv1.ConfigChange_SET},
	}
	for _, test := range valid {
		t.Run("valid_"+strings.ReplaceAll(test.path, ".", "_"), func(t *testing.T) {
			formula := &resources.TestFormula{}
			if err := applyConfigChange(root, formula, &builderv1.ConfigChange{Path: test.path, Value: test.value, Op: test.op}); err != nil {
				t.Fatalf("valid change rejected: %v", err)
			}
		})
	}

	invalid := []struct {
		name  string
		path  string
		value string
		op    builderv1.ConfigChange_Op
	}{
		{name: "unknown key", path: "test.provisioning.typo", value: "true", op: builderv1.ConfigChange_SET},
		{name: "requirement file", path: "test.provisioning.requirements", value: "requirements/test.txt", op: builderv1.ConfigChange_APPEND},
		{name: "requirement file set", path: "test.provisioning.requirements", value: "requirements.txt", op: builderv1.ConfigChange_SET},
		{name: "placeholder package", path: "test.provisioning.with", value: "<code-unit-root>", op: builderv1.ConfigChange_APPEND},
		{name: "local path package", path: "test.provisioning.with", value: ".", op: builderv1.ConfigChange_APPEND},
		{name: "invalid boolean", path: "test.provisioning.editable", value: "yes", op: builderv1.ConfigChange_SET},
		{name: "append scalar", path: "test.provisioning.python", value: "3.10", op: builderv1.ConfigChange_APPEND},
		{name: "invalid timestamp", path: "test.provisioning.exclude_newer", value: "tomorrow", op: builderv1.ConfigChange_SET},
		{name: "missing cwd", path: "test.provisioning.cwd", value: "missing", op: builderv1.ConfigChange_SET},
		{name: "empty extra list", path: "test.provisioning.extras", value: ",", op: builderv1.ConfigChange_APPEND},
		{name: "valued unset", path: "test.provisioning.with", value: "pytest", op: builderv1.ConfigChange_UNSET},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			formula := &resources.TestFormula{}
			err := applyConfigChange(root, formula, &builderv1.ConfigChange{Path: test.path, Value: test.value, Op: test.op})
			if err == nil {
				t.Fatalf("invalid change was accepted: %+v", test)
			}
			if !testFormulaEmpty(formula) {
				t.Fatalf("rejected change mutated formula: %+v", formula)
			}
		})
	}
}

func TestConfigureRejectsCrossTypedValueBeforePersistence(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	configured := &resources.Service{
		Name:    "python-unit",
		Version: "0.0.0",
		Agent:   &resources.Agent{Kind: "codefly:service", Name: "python"},
	}
	configured.WithDir(root)
	if err := configured.Save(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, resources.ServiceConfigurationName))
	if err != nil {
		t.Fatal(err)
	}

	svc := pythonservice.New(configured.Agent)
	svc.Base.Service = configured
	svc.SourceLocation = root
	response, err := New(svc).Configure(ctx, &builderv1.ConfigureRequest{Changes: []*builderv1.ConfigChange{{
		Path: "test.provisioning.with", Value: "<code-unit-root>", Op: builderv1.ConfigChange_APPEND,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if response.GetState().GetState() != builderv1.ConfigureStatus_ERROR {
		t.Fatalf("cross-typed value was accepted: %+v", response)
	}
	if message := response.GetState().GetMessage(); !strings.Contains(message, "test.provisioning.with") || !strings.Contains(message, "<code-unit-root>") {
		t.Fatalf("rejection is not actionable: %q", message)
	}
	if configured.Test != nil {
		t.Fatalf("rejected configuration mutated live service: %+v", configured.Test)
	}
	after, err := os.ReadFile(filepath.Join(root, resources.ServiceConfigurationName))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("rejected configuration changed persistence\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestConfigureSerializesConcurrentAdditiveRepairs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	configured := &resources.Service{
		Name:    "python-unit",
		Version: "0.0.0",
		Agent:   &resources.Agent{Kind: "codefly:service", Name: "python"},
	}
	configured.WithDir(dir)
	if err := configured.Save(ctx); err != nil {
		t.Fatal(err)
	}
	svc := pythonservice.New(configured.Agent)
	svc.Base.Service = configured
	b := New(svc)

	start := make(chan struct{})
	errors := make(chan error, 2)
	var workers sync.WaitGroup
	for _, dependency := range []string{"pytest", "hypothesis"} {
		dependency := dependency
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			response, err := b.Configure(ctx, &builderv1.ConfigureRequest{Changes: []*builderv1.ConfigChange{{
				Path: "test.provisioning.with", Value: dependency, Op: builderv1.ConfigChange_APPEND,
			}}})
			if err != nil {
				errors <- err
				return
			}
			if response.GetState().GetState() != builderv1.ConfigureStatus_SUCCESS {
				errors <- fmt.Errorf("configure %s: %s", dependency, response.GetState().GetMessage())
			}
		}()
	}
	close(start)
	workers.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}

	dependencies := strings.Split(configured.Test.Provisioning["with"], ",")
	sort.Strings(dependencies)
	if got := strings.Join(dependencies, ","); got != "hypothesis,pytest" {
		t.Fatalf("concurrent additive repairs = %q, want both values", got)
	}
	reloaded, err := resources.LoadServiceFromDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	persisted := strings.Split(reloaded.Test.Provisioning["with"], ",")
	sort.Strings(persisted)
	if got := strings.Join(persisted, ","); got != "hypothesis,pytest" {
		t.Fatalf("persisted concurrent repairs = %q, want both values", got)
	}
}

func TestConfigureRefusesRequirementFilesWithTheUvRemedy(t *testing.T) {
	err := applyConfigChange(t.TempDir(), &resources.TestFormula{}, &builderv1.ConfigChange{
		Path: "test.provisioning.requirements", Value: "requirements.txt", Op: builderv1.ConfigChange_APPEND,
	})
	if !errors.Is(err, pythondeps.ErrRequirementFiles) || !strings.Contains(err.Error(), "uv add -r") {
		t.Fatalf("requirements change = %v, want the uv-only refusal", err)
	}
}
