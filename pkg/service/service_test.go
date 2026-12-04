package service_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	agentv1 "github.com/codefly-dev/core/generated/go/codefly/services/agent/v1"
	"github.com/codefly-dev/core/resources"
	runners "github.com/codefly-dev/core/runners/base"

	pythonservice "github.com/codefly-dev/service-python/pkg/service"
)

// TestNew verifies a generic Python Service can be constructed and carries
// a non-nil Base + Settings. This is the foundation every specialization
// embeds; if this breaks, every downstream agent breaks.
func TestNew(t *testing.T) {
	svc := pythonservice.New(&resources.Agent{
		Kind:      "codefly:service",
		Publisher: "codefly.dev",
		Name:      "python",
		Version:   "0.0.1",
	})
	if svc == nil {
		t.Fatal("New returned nil")
	}
	if svc.Base == nil {
		t.Fatal("Service.Base is nil — services.Base embedding broken")
	}
	if svc.Settings == nil {
		t.Fatal("Service.Settings is nil")
	}
	if svc.SourceLocation != "" {
		t.Fatalf("SourceLocation should be empty before Load, got %q", svc.SourceLocation)
	}
}

// TestSettingsYAMLInline proves the inline-embed pattern specializations
// rely on: a specialization's Settings struct can embed pythonservice.Settings
// with yaml:",inline" and unmarshalling produces a flat YAML shape.
//
// Specializations depend on this: if we ever change Settings to non-inline,
// every specialization's YAML fixtures silently break.
func TestSettingsYAMLInline(t *testing.T) {
	type fastapiSettings struct {
		pythonservice.Settings `yaml:",inline"`
		HotReload              bool `yaml:"hot-reload"`
	}

	src := []byte(`
python-version: "3.12"
hot-reload: true
`)

	var s fastapiSettings
	if err := yaml.Unmarshal(src, &s); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if s.PythonVersion != "3.12" {
		t.Errorf("inherited PythonVersion not populated: got %q want 3.12", s.PythonVersion)
	}
	if !s.HotReload {
		t.Error("local HotReload not populated")
	}
}

// TestGetAgentInformationGeneric asserts the generic advertisement shape.
// Specializations override this, so the test locks in the *generic*
// contract — break this and callers assuming a generic python plugin is
// capability-BUILDER+RUNTIME and language-PYTHON will notice.
func TestGetAgentInformationGeneric(t *testing.T) {
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	info, err := svc.GetAgentInformation(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetAgentInformation: %v", err)
	}
	if len(info.Languages) != 1 || info.Languages[0].Type.String() != "PYTHON" {
		t.Errorf("expected single PYTHON language, got %+v", info.Languages)
	}
	if len(info.Protocols) != 0 {
		t.Errorf("generic python should advertise no protocols, got %d", len(info.Protocols))
	}
	var provisioning *agentv1.ConfigurationValueDetail
	for _, detail := range info.GetConfigurationDetails() {
		if detail.GetName() == "test.provisioning" {
			provisioning = detail
			break
		}
	}
	if provisioning == nil {
		t.Fatal("generic python must advertise test.provisioning configuration")
	}
	if !strings.Contains(provisioning.GetDescription(), "UNSET") {
		t.Fatalf("configuration contract does not advertise reset semantics: %q", provisioning.GetDescription())
	}
	fields := map[string]bool{}
	for _, field := range provisioning.GetFields() {
		fields[field.GetName()] = true
	}
	for _, required := range []string{"editable", "with", "extras", "no_build_isolation", "persistent_venv", "cwd"} {
		if !fields[required] {
			t.Errorf("test.provisioning does not advertise supported field %q", required)
		}
	}
	if fields["requirements"] {
		t.Error("test.provisioning must not advertise requirement files: Python dependencies are uv only")
	}
	if len(info.Techniques) == 0 {
		t.Fatal("environment-healing technique is missing")
	}
	for _, required := range []string{"no_build_isolation=true", "preserve the editable source install", "pip requirements files (they are refused", "Never put paths or placeholders in `with`", "UNSET"} {
		if !strings.Contains(info.Techniques[0].GetPrompt(), required) {
			t.Errorf("environment-healing technique missing %q: %s", required, info.Techniques[0].GetPrompt())
		}
	}
}

// TestActiveEnvironmentPublishAndClear locks in the contract specializations use:
// what Init publishes is what Code, Tooling and the REPL read, and what Stop
// clears sends them back to the standalone fallback.
func TestActiveEnvironmentPublishAndClear(t *testing.T) {
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	if svc.ActiveEnvironment() != nil {
		t.Fatal("a Service with no specialization environment must read nil")
	}

	env, err := runners.NewNativeEnvironment(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("native environment: %v", err)
	}
	svc.SetActiveEnvironment(env)
	if svc.ActiveEnvironment() != env {
		t.Fatal("published environment is not the one readers get")
	}

	svc.SetActiveEnvironment(nil)
	if svc.ActiveEnvironment() != nil {
		t.Fatal("cleared environment must read nil, not a shut-down one")
	}
}

// TestActiveEnvironmentUnderConcurrentPublishAndRead is the -race guard for the
// field itself: a specialization publishes from Init and clears from Stop
// while Code, Tooling and the REPL read on their own gRPC goroutines.
func TestActiveEnvironmentUnderConcurrentPublishAndRead(t *testing.T) {
	svc := pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"})
	env, err := runners.NewNativeEnvironment(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("native environment: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 1000; i++ {
			svc.SetActiveEnvironment(env)
			svc.SetActiveEnvironment(nil)
		}
	}()
	for readers := 0; readers < 3; readers++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				if got := svc.ActiveEnvironment(); got != nil && got != env {
					t.Errorf("read an environment that was never published: %#v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
}
