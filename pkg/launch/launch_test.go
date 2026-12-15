package launch

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"

	basev1 "github.com/codefly-dev/core/generated/go/codefly/base/v1"
	runtimev1 "github.com/codefly-dev/core/generated/go/codefly/services/runtime/v1"
	"github.com/codefly-dev/core/resources"
	"github.com/codefly-dev/core/standards"
	"github.com/stretchr/testify/require"
)

// TestUnresolvedDependencies pins the diagnostic for dependency addresses that
// no runtime context can reach — AddEndpoints drops those silently, which would
// otherwise surface as a missing variable deep inside the running service.
func TestUnresolvedDependencies(t *testing.T) {
	reachable := dependencyMapping()
	unreachable := dependencyMapping()
	unreachable.Endpoint.Service = "cache"
	unreachable.Instances[0].Access = resources.NewContainerNetworkAccess()

	mappings := []*basev1.NetworkMapping{reachable, unreachable, nil}
	require.Equal(t, []string{"mod/cache/rest"}, UnresolvedDependencies(mappings, resources.NewNativeNetworkAccess()))
	require.Empty(t, UnresolvedDependencies([]*basev1.NetworkMapping{reachable}, resources.NewNativeNetworkAccess()))
}

// TestTailWriterKeepsRecentLines pins the bounded ring the exit diagnostic is
// built from: the tail of a traceback is what identifies the failure, and it
// must survive however the process chunked its output.
func TestTailWriterKeepsRecentLines(t *testing.T) {
	writer := NewTailWriter(3)
	for i := range 5 {
		_, err := fmt.Fprintf(writer, "line-%d\n", i)
		require.NoError(t, err)
	}
	require.Equal(t, "line-2\nline-3\nline-4", writer.Tail())

	split := NewTailWriter(3)
	_, err := split.Write([]byte("Import"))
	require.NoError(t, err)
	_, err = split.Write([]byte("Error: boom\n\n"))
	require.NoError(t, err)
	require.Equal(t, "ImportError: boom", split.Tail())

	unterminated := NewTailWriter(3)
	_, err = unterminated.Write([]byte("dying words"))
	require.NoError(t, err)
	require.Equal(t, "dying words", unterminated.Tail())
}

// The fingerprint names every StartRequest field that reaches the process, in
// an order that does not depend on map iteration, and nothing else.
func TestStartInputsAreStableAndIgnoreSpecs(t *testing.T) {
	request := func(specs string) *runtimev1.StartRequest {
		return &runtimev1.StartRequest{
			Fixture:   "demo",
			Overrides: map[string]string{"B": "2", "A": "1"},
			Specs:     &basev1.Specs{Fields: map[string]*basev1.SpecValue{specs: {}}},
		}
	}
	first := StartInputs(request("one"))
	require.Equal(t, first, StartInputs(request("two")), "a specs-only change must not cost a restart")
	require.Equal(t, "fixture demo\noverride A=1\noverride B=2", first)
}

// A current override wins over the configuration that names the same key; a
// withdrawn one gives way to it again.
func TestOverridesWinAndWithdrawnOnesRevert(t *testing.T) {
	envs := []*resources.EnvironmentVariable{
		resources.Env("KEY", "stale-override"),
		resources.Env("KEY", "configured"),
		resources.Env("OTHER", "kept"),
	}
	resolved := WithOverrides(envs, map[string]string{"KEY": "set"}, nil)
	require.Equal(t, []string{"OTHER=kept", "KEY=set"}, rendered(resolved))

	resolved = WithOverrides(envs, nil, map[string]int{"KEY": 1})
	require.Equal(t, []string{"KEY=configured", "OTHER=kept"}, rendered(resolved))

	require.Equal(t, envs, WithOverrides(envs, nil, nil))
}

func rendered(envs []*resources.EnvironmentVariable) []string {
	var out []string
	for _, env := range envs {
		out = append(out, env.Key+"="+env.ValueAsString())
	}
	return out
}

func TestHTTPTargetIsTheRootURL(t *testing.T) {
	address := net.JoinHostPort("service.invalid", strconv.Itoa(int(standards.Port(standards.HTTP))))
	require.Equal(t, "http://"+address+"/", HTTPTarget(address))
	require.Equal(t, "https://h.invalid/", HTTPTarget("https://h.invalid/"))
	require.True(t, strings.HasSuffix(HTTPTarget("http://h.invalid"), "/"))
}

func dependencyMapping() *basev1.NetworkMapping {
	return &basev1.NetworkMapping{
		Endpoint: &basev1.Endpoint{Module: "mod", Service: "store", Name: "rest", Api: standards.REST},
		Instances: []*basev1.NetworkInstance{{
			Access:   resources.NewNativeNetworkAccess(),
			Hostname: "store.invalid",
			Port:     uint32(standards.Port(standards.REST)),
			Address:  "http://" + net.JoinHostPort("store.invalid", strconv.Itoa(int(standards.Port(standards.REST)))),
		}},
	}
}
