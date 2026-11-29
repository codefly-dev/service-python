package builder

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codefly-dev/core/agents/services/audit"
	builderv1 "github.com/codefly-dev/core/generated/go/codefly/services/builder/v1"
	"github.com/codefly-dev/core/resources"

	pythonservice "github.com/codefly-dev/service-python/pkg/service"
)

func answerScan(t *testing.T, result *audit.Result, err error) {
	t.Helper()
	original := scanPython
	scanPython = func(context.Context, string, bool) (*audit.Result, error) { return result, err }
	t.Cleanup(func() { scanPython = original })
}

// TestAuditNamesRequirementsTheScannerWasNotGiven guards the response a clean
// scan produces when part of the lock was withheld from the scanner: the
// status message must name each withheld requirement and why, or the clean
// state reads as covering dependencies nobody assessed.
func TestAuditNamesRequirementsTheScannerWasNotGiven(t *testing.T) {
	const requirement = "authority-client @ git+https://example.test/authority@75e89768397fe1d0efee026a3d37c20633e1d350"
	const reason = "a git source carries no hash"
	answerScan(t, &audit.Result{
		Tool:       "uv-export+pip-audit",
		Language:   "PYTHON",
		NotAudited: []audit.NotAudited{{Requirement: requirement, Reason: reason}},
	}, nil)
	b := New(pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"}))

	response, err := b.Audit(context.Background(), &builderv1.AuditRequest{})
	if err != nil {
		t.Fatal(err)
	}
	message := response.GetState().GetMessage()
	for _, want := range []string{"not audited", requirement, reason} {
		if !strings.Contains(message, want) {
			t.Fatalf("audit message %q does not name %q", message, want)
		}
	}
	if response.GetState().GetState() == builderv1.AuditStatus_ERROR {
		t.Fatalf("a withheld requirement is reported, not an error: %+v", response.GetState())
	}
	if response.GetTool() != "uv-export+pip-audit" || response.GetLanguage() != "PYTHON" {
		t.Fatalf("scan identity lost: tool %q language %q", response.GetTool(), response.GetLanguage())
	}
}

// A scan that audited everything says nothing about withheld requirements.
func TestAuditOfAFullyAuditedLockNamesNothingWithheld(t *testing.T) {
	answerScan(t, &audit.Result{Tool: "uv-export+pip-audit", Language: "PYTHON"}, nil)
	b := New(pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"}))

	response, err := b.Audit(context.Background(), &builderv1.AuditRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if message := response.GetState().GetMessage(); strings.Contains(message, "not audited") {
		t.Fatalf("nothing was withheld, yet the message is %q", message)
	}
}

// A scanner that could not run stays an error: it is never a clean result.
func TestAuditFailsClosedWhenTheScanFails(t *testing.T) {
	answerScan(t, nil, errors.New("pip-audit unavailable"))
	b := New(pythonservice.New(&resources.Agent{Kind: "codefly:service", Name: "python"}))

	response, err := b.Audit(context.Background(), &builderv1.AuditRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if response.GetState().GetState() != builderv1.AuditStatus_ERROR {
		t.Fatalf("a failed scan must be an error: %+v", response.GetState())
	}
}
